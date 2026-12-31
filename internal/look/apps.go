package look

import (
	"cmp"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
)

var errNotThere = errors.New("there is no such container")

// Apps asks Docker, but only if Docker runs: a question to its socket would start
// it, also if the owner stopped it.
func Apps(ctx context.Context, root string) Part[[]App] {
	now := time.Now()
	problem, err := dockerState(ctx)
	if problem != "" || err != nil {
		p := newPart[[]App](now, nil, err)
		p.Problem = cmp.Or(p.Problem, problem)
		return p
	}
	boxes, err := containers(ctx, source(root))
	if err != nil {
		return newPart[[]App](now, nil, err)
	}
	return newPart(now, apps(boxes), nil)
}

func dockerState(ctx context.Context) (problem string, err error) {
	out, err := output(ctx, "systemctl", "show", "--property=Id,LoadState,ActiveState,UnitFileState", "docker.service", "docker.socket")
	if err != nil {
		return "", err
	}
	units := show(out)
	docker, socket := units["docker.service"], units["docker.socket"]
	on := func(u map[string]string) bool { return strings.HasPrefix(u["UnitFileState"], "enabled") }
	switch {
	case docker["LoadState"] != "loaded":
		return Absent, nil
	case docker["ActiveState"] == "active" || docker["ActiveState"] == "reloading":
		return "", nil
	case docker["ActiveState"] == "activating":
		return Reading, nil
	case on(docker) || on(socket):
		return Off, nil
	default:
		return Absent, nil
	}
}

// container is one container of Docker, with only what an app needs.
type container struct {
	name, project, image, state string
	since                       time.Time
	tries                       int
	memory                      uint64
	ports                       []int
}

/* ---------- Docker ---------- */

// ask gets one page of Docker through its socket.
func ask(ctx context.Context, root source, path string) (*http.Response, error) {
	client := http.Client{Transport: &http.Transport{
		DisableKeepAlives: true,
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "unix", root.path("run/docker.sock"))
		},
	}}
	// 1.44 works with Docker 25 and all later ones.
	r, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://docker/v1.44"+path, nil)
	if err != nil {
		return nil, err
	}
	answer, err := client.Do(r)
	if err != nil {
		return nil, err
	}
	if answer.StatusCode != http.StatusOK {
		answer.Body.Close()
		if answer.StatusCode == http.StatusNotFound {
			return nil, errNotThere
		}
		return nil, fmt.Errorf("Docker answered %s", answer.Status)
	}
	return answer, nil
}

func get(ctx context.Context, root source, path string, into any) error {
	answer, err := ask(ctx, root, path)
	if err != nil {
		return err
	}
	defer answer.Body.Close()
	return json.NewDecoder(io.LimitReader(answer.Body, 16<<20)).Decode(into)
}

func containers(ctx context.Context, root source) ([]container, error) {
	var list []struct {
		ID     string `json:"Id"`
		Names  []string
		Image  string
		Labels map[string]string
		Ports  []struct {
			IP         string
			PublicPort int
			Type       string
		}
	}
	if err := get(ctx, root, "/containers/json?all=1", &list); err != nil {
		return nil, err
	}
	var all []container
	for _, l := range list {
		var more inspected
		if err := get(ctx, root, "/containers/"+url.PathEscape(l.ID)+"/json", &more); errors.Is(err, errNotThere) {
			continue // it went away since the list
		} else if err != nil {
			return nil, err
		}
		c := container{name: l.ID, project: l.Labels["com.docker.compose.project"], image: l.Image, state: more.state(time.Now()), since: more.since(), tries: more.RestartCount}
		if len(l.Names) > 0 {
			c.name = strings.TrimPrefix(l.Names[0], "/")
		}
		for _, p := range l.Ports {
			ip, _ := netip.ParseAddr(p.IP)
			if p.Type == "tcp" && p.PublicPort > 0 && !ip.IsLoopback() {
				c.ports = append(c.ports, p.PublicPort)
			}
		}
		if more.HostConfig.NetworkMode == "host" {
			for name := range more.Config.ExposedPorts {
				if n, ok := strings.CutSuffix(name, "/tcp"); ok {
					port, _ := strconv.Atoi(n)
					c.ports = append(c.ports, port)
				}
			}
		}
		if more.State.Status == "running" {
			c.memory = root.memoryOf(more.State.Pid)
		}
		all = append(all, c)
	}
	return all, nil
}

type inspected struct {
	State struct {
		Status, Error         string
		ExitCode, Pid         int
		OOMKilled             bool
		StartedAt, FinishedAt time.Time
		Health                struct{ Status string }
	}
	RestartCount int
	HostConfig   struct {
		NetworkMode   string
		RestartPolicy struct{ Name string }
	}
	Config struct{ ExposedPorts map[string]struct{} }
}

func (c inspected) since() time.Time {
	if c.State.Status == "running" || c.State.FinishedAt.Year() < 2 {
		return c.State.StartedAt
	}
	return c.State.FinishedAt
}

// state turns the words of Docker into ours.
func (c inspected) state(now time.Time) string {
	s := c.State
	switch s.Status {
	case "restarting":
		return "failing"
	case "running":
		switch {
		case c.RestartCount >= 3 && now.Sub(s.StartedAt) < time.Minute:
			return "failing"
		case s.Health.Status == "starting":
			return "starting"
		case s.Health.Status == "unhealthy":
			return "sick"
		}
		return "on"
	case "dead":
		return "stopped"
	case "exited", "created":
		always := c.HostConfig.RestartPolicy.Name == "always" || c.HostConfig.RestartPolicy.Name == "unless-stopped"
		switch {
		case s.Error != "", s.OOMKilled:
			return "stopped"
		// Docker starts these again itself, unless a person stopped them.
		case always, s.Status == "created", slices.Contains([]int{0, 137, 143}, s.ExitCode):
			return "off"
		}
		return "stopped"
	}
	return "off"
}

/* ---------- One app from its containers ---------- */

// From good to bad. A part that is off beside others that run does not count: it
// did its work and ended, or a person stopped it.
var badness = map[string]int{"off": 0, "on": 1, "starting": 2, "sick": 3, "stopped": 4, "failing": 5}

func apps(boxes []container) []App {
	groups := map[string][]container{}
	for _, c := range boxes {
		id := cmp.Or(c.project, c.name)
		groups[id] = append(groups[id], c)
	}
	all := []App{}
	for id, group := range groups {
		slices.SortFunc(group, func(a, b container) int { return strings.Compare(a.name, b.name) })
		worst := slices.MaxFunc(group, func(a, b container) int { return cmp.Compare(badness[a.state], badness[b.state]) })
		main := group[0]
		if i := slices.IndexFunc(group, func(c container) bool { return len(c.ports) > 0 }); i >= 0 {
			main = group[i]
		}
		speaker := worst
		if worst.state == "on" || worst.state == "off" {
			speaker = main
		}
		a := App{ID: id, Name: id, Image: main.image, State: worst.state, Since: speaker.since, Tries: worst.tries, Ports: []int{}, Speaker: speaker.name}
		for _, c := range group {
			a.Memory += c.memory
			a.Ports = append(a.Ports, c.ports...)
			a.Containers = append(a.Containers, c.name)
		}
		slices.Sort(a.Ports)
		a.Ports = slices.Compact(a.Ports)
		all = append(all, a)
	}
	slices.SortFunc(all, func(a, b App) int {
		return cmp.Or(strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)), strings.Compare(a.ID, b.ID))
	})
	return all
}

/* ---------- The last lines ---------- */

// Log gives the last 50 lines of a container. They can have secrets: never keep
// them and never write them to our own log.
func Log(ctx context.Context, root, container string) ([]string, error) {
	answer, err := ask(ctx, source(root), "/containers/"+url.PathEscape(container)+"/logs?stdout=1&stderr=1&tail="+strconv.Itoa(logLines))
	if err != nil {
		return nil, err
	}
	defer answer.Body.Close()
	body := io.LimitReader(answer.Body, logBytes)
	if answer.Header.Get("Content-Type") != "application/vnd.docker.multiplexed-stream" {
		text, err := io.ReadAll(body)
		return tidy(string(text)), err
	}
	// Each piece has 8 bytes before it: the way (1 or 2), three zeros, the length.
	var text strings.Builder
	var head [8]byte
	for {
		if _, err := io.ReadFull(body, head[:]); err != nil {
			break
		}
		if _, err := io.CopyN(&text, body, int64(binary.BigEndian.Uint32(head[4:]))); err != nil {
			break
		}
	}
	return tidy(text.String()), ctx.Err()
}
