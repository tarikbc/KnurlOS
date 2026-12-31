package look

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

type box struct {
	name, project, ports, inspect string
}

const dockerRuns = "Id=docker.service\nLoadState=loaded\nActiveState=active\nUnitFileState=enabled\n\nId=docker.socket\nLoadState=loaded\nActiveState=active\nUnitFileState=enabled\n"

// docker answers like Docker on a socket. It gives the root, and how often somebody asked.
func docker(t *testing.T, systemd string, boxes []box, logs http.HandlerFunc) (root string, asked *atomic.Int32) {
	t.Helper()
	root, err := os.MkdirTemp("/tmp", "look") // the path of a socket must be short
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(root) })
	if err := os.Mkdir(filepath.Join(root, "run"), 0o755); err != nil {
		t.Fatal(err)
	}
	l, err := net.Listen("unix", filepath.Join(root, "run/docker.sock"))
	if err != nil {
		t.Fatal(err)
	}
	asked = new(atomic.Int32)
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1.44/containers/json", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("all") != "1" {
			t.Error("the list has not all containers")
		}
		var list []string
		for _, b := range boxes {
			labels := "{}"
			if b.project != "" {
				labels = fmt.Sprintf(`{"com.docker.compose.project": %q}`, b.project)
			}
			list = append(list, fmt.Sprintf(`{"Id": "id-%s", "Names": ["/%s"], "Image": "example/%s:1", "Labels": %s, "Ports": [%s]}`, b.name, b.name, b.name, labels, b.ports))
		}
		fmt.Fprintf(w, "[%s]", strings.Join(list, ","))
	})
	mux.HandleFunc("GET /v1.44/containers/{id}/json", func(w http.ResponseWriter, r *http.Request) {
		for _, b := range boxes {
			if "id-"+b.name == r.PathValue("id") && b.inspect != "" {
				fmt.Fprint(w, b.inspect)
				return
			}
		}
		http.Error(w, `{"message": "No such container"}`, http.StatusNotFound)
	})
	if logs != nil {
		mux.HandleFunc("GET /v1.44/containers/{id}/logs", logs)
	}
	s := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked.Add(1)
		mux.ServeHTTP(w, r)
	})}
	go s.Serve(l)
	t.Cleanup(func() { s.Close() })
	dir := programs(t, map[string]string{"systemctl": "cat docker"})
	put(t, dir, "docker", systemd)
	return root, asked
}

func state(status string, more ...string) string {
	s := map[string]any{"Status": status, "StartedAt": time.Now().Add(-time.Hour).Format(time.RFC3339Nano), "FinishedAt": time.Now().Add(-time.Minute).Format(time.RFC3339Nano)}
	top := map[string]any{"State": s, "RestartCount": 0}
	host := map[string]any{"RestartPolicy": map[string]string{"Name": "no"}}
	for _, m := range more {
		k, v, _ := strings.Cut(m, "=")
		var value any
		if json.Unmarshal([]byte(v), &value) != nil {
			value = v
		}
		switch k {
		case "RestartCount":
			top[k] = value
		case "Policy":
			host["RestartPolicy"] = map[string]any{"Name": value}
		case "NetworkMode":
			host[k] = value
		case "Config":
			top[k] = value
		case "Health":
			s[k] = map[string]any{"Status": value}
		default:
			s[k] = value
		}
	}
	top["HostConfig"] = host
	b, _ := json.Marshal(top)
	return string(b)
}

func TestAppStates(t *testing.T) {
	now := "StartedAt=" + time.Now().Add(-5*time.Second).Format(time.RFC3339Nano)
	for _, c := range []struct{ name, inspect, want string }{
		{"no-test", state("running"), "on"},
		{"none", state("running", "Health=none"), "on"},
		{"healthy", state("running", "Health=healthy"), "on"},
		{"health-starts", state("running", "Health=starting"), "starting"},
		{"unhealthy", state("running", "Health=unhealthy"), "sick"},
		{"restarting", state("restarting", "RestartCount=2"), "failing"},
		{"again-and-again", state("running", now, "RestartCount=3"), "failing"},
		{"some-time-ago", state("running", "RestartCount=9"), "on"},
		{"new", state("running", now), "on"},
		{"port-in-use", state("exited", "ExitCode=128", "Error=address already in use", "Policy=always"), "stopped"},
		{"port-in-use-first-start", state("created", "ExitCode=128", "Error=address already in use"), "stopped"},
		{"no-memory", state("exited", "ExitCode=137", "OOMKilled=true"), "stopped"},
		{"a-person-stopped-it", state("exited", "ExitCode=1", "Policy=unless-stopped"), "off"},
		{"done", state("exited", "ExitCode=0"), "off"},
		{"killed", state("exited", "ExitCode=137"), "off"},
		{"ended-by-signal", state("exited", "ExitCode=143"), "off"},
		{"never-started", state("created"), "off"},
		{"fault", state("exited", "ExitCode=3", "Policy=on-failure"), "stopped"},
		{"dead", state("dead", "ExitCode=0"), "stopped"},
		{"paused", state("paused"), "off"},
	} {
		root, _ := docker(t, dockerRuns, []box{{name: c.name, inspect: c.inspect}}, nil)
		got := Apps(context.Background(), root)
		if got.Problem != "" || len(got.Values) != 1 || got.Values[0].State != c.want || got.Values[0].Name != c.name {
			t.Errorf("%s: %+v, want %s", c.name, got, c.want)
		}
	}
}

func TestAppsOfOneProject(t *testing.T) {
	root, _ := docker(t, dockerRuns, []box{
		{name: "photos-db", project: "photos", inspect: state("running", "Pid=11")},
		{name: "photos-prepare", project: "photos", inspect: state("exited", "ExitCode=0")},
		{name: "photos-server", project: "photos", ports: `{"IP": "0.0.0.0", "PublicPort": 2283, "Type": "tcp"}`, inspect: state("running", "Pid=12")},
		{name: "photos-learning", project: "photos", inspect: state("running", "Pid=13", "Health=unhealthy")},
		{name: "gone-since-the-list", inspect: ""},
		{name: "alone", inspect: state("running")},
	}, nil)
	for i, n := range []string{"11", "12", "13"} {
		put(t, root, "proc/"+n+"/cgroup", "0::/system.slice/docker-"+n+".scope\n")
		put(t, root, "sys/fs/cgroup/system.slice/docker-"+n+".scope/memory.current", fmt.Sprintf("%d\n", 1100*(i+1)))
		put(t, root, "sys/fs/cgroup/system.slice/docker-"+n+".scope/memory.stat", "inactive_file 100\n")
	}
	got := Apps(context.Background(), root).Values
	if len(got) != 2 || got[0].ID != "alone" || got[1].ID != "photos" {
		t.Fatalf("%+v", got)
	}
	a := got[1]
	if a.State != "sick" || a.Memory != 1000+2100+3200 || a.Image != "example/photos-server:1" || !slices.Equal(a.Ports, []int{2283}) {
		t.Errorf("%+v", a)
	}
	if want := []string{"photos-db", "photos-learning", "photos-prepare", "photos-server"}; !slices.Equal(a.Containers, want) {
		t.Errorf("%q", a.Containers)
	}
	if a.Speaker != "photos-learning" { // its lines say why the app is sick
		t.Errorf("speaker %q", a.Speaker)
	}
}

func TestDockerIsNotStarted(t *testing.T) {
	units := func(load, active, service, socket string) string {
		return fmt.Sprintf("Id=docker.service\nLoadState=%s\nActiveState=%s\nUnitFileState=%s\n\nId=docker.socket\nLoadState=%s\nActiveState=active\nUnitFileState=%s\n", load, active, service, load, socket)
	}
	for _, c := range []struct{ name, systemd, want string }{
		{"not installed", units("not-found", "inactive", "", ""), Absent},
		{"turned off by the owner", units("loaded", "inactive", "disabled", "disabled"), Absent},
		{"stopped", units("loaded", "inactive", "enabled", "enabled"), Off},
		{"stopped, and only the socket is on", units("loaded", "failed", "disabled", "enabled"), Off},
		{"it starts now", units("loaded", "activating", "enabled", "enabled"), Reading},
	} {
		root, asked := docker(t, c.systemd, []box{{name: "a", inspect: state("running")}}, nil)
		if got := Apps(context.Background(), root); got.Problem != c.want || len(got.Values) != 0 {
			t.Errorf("%s: %+v, want %s", c.name, got, c.want)
		}
		if asked.Load() != 0 {
			t.Errorf("%s: Docker was asked", c.name)
		}
	}
}

func TestPortsOnce(t *testing.T) {
	root, _ := docker(t, dockerRuns, []box{
		{name: "a", ports: `{"IP": "0.0.0.0", "PublicPort": 8096, "Type": "tcp"}, {"IP": "::", "PublicPort": 8096, "Type": "tcp"}, {"IP": "127.0.0.1", "PublicPort": 9000, "Type": "tcp"}, {"IP": "::1", "PublicPort": 9001, "Type": "tcp"}, {"IP": "0.0.0.0", "PublicPort": 1900, "Type": "udp"}, {"PrivatePort": 70, "Type": "tcp"}, {"IP": "192.168.1.5", "PublicPort": 80, "Type": "tcp"}`, inspect: state("running")},
		{name: "host", inspect: state("running", "NetworkMode=host", `Config={"ExposedPorts": {"8123/tcp": {}, "5353/udp": {}}}`)},
	}, nil)
	got := Apps(context.Background(), root).Values
	if len(got) != 2 || !slices.Equal(got[0].Ports, []int{80, 8096}) || !slices.Equal(got[1].Ports, []int{8123}) {
		t.Errorf("%+v", got)
	}
}

func TestLogLines(t *testing.T) {
	frame := func(s string) string {
		h := make([]byte, 8)
		h[0] = 2
		binary.BigEndian.PutUint32(h[4:], uint32(len(s)))
		return string(h) + s
	}
	long := strings.Repeat("é", 5000)
	var tail string
	root, _ := docker(t, dockerRuns, nil, func(w http.ResponseWriter, r *http.Request) {
		tail = r.URL.Query().Get("tail")
		if r.PathValue("id") == "tty" {
			w.Header().Set("Content-Type", "application/vnd.docker.raw-stream")
			fmt.Fprint(w, "10 %\r50 %\r100 %\r\nplain <b>text</b>\n")
			return
		}
		w.Header().Set("Content-Type", "application/vnd.docker.multiplexed-stream")
		if r.PathValue("id") == "many" {
			for i := range 80 {
				fmt.Fprint(w, frame(fmt.Sprintf("line %d\n", i)))
			}
			return
		}
		// One line can come in two parts.
		fmt.Fprint(w, frame("\x1b[31mred\x1b[0m fault\x07\n"), frame("one "), frame("line\n\n"), frame("broken \xff letter\n"), frame(long+"\n"))
	})
	got, err := Log(context.Background(), root, "frames")
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"red fault", "one line", "broken \uFFFD letter", strings.Repeat("é", 300) + "…"}; !slices.Equal(got, want) {
		t.Errorf("%q", got)
	}
	if tail != "50" {
		t.Errorf("tail %q", tail)
	}
	if got, _ := Log(context.Background(), root, "tty"); !slices.Equal(got, []string{"100 %", "plain <b>text</b>"}) {
		t.Errorf("%q", got)
	}
	if got, _ := Log(context.Background(), root, "many"); len(got) != 50 || got[49] != "line 79" {
		t.Errorf("%d lines: %q", len(got), got)
	}
}
