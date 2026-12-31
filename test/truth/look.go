package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// said is the answer of KnurlOS.
type said struct {
	Now      time.Time
	Findings []struct {
		Key, About string
		Values     map[string]string
	}
	Facts struct {
		Storages struct {
			Problem string
			Values  []storage
		}
		Disks struct {
			Problem string
			Values  []struct {
				ID, Serial string
				Size       uint64
				Locked     bool
			}
		}
		Health struct {
			Problem string
			Values  map[string]struct {
				Problem         string
				Asleep, Failing bool
				Temp            int
				Bad             uint64
			}
		}
		Memory struct {
			Problem string
			Values  struct{ Total, Used uint64 }
		}
		Apps struct {
			Problem string
			Values  []struct {
				ID, State  string
				Containers []string
			}
		}
		Machines struct {
			Problem string
			Values  []struct {
				Name string
				On   bool
			}
		}
		Jobs struct {
			Problem string
			Values  []struct{ ID, Result string }
		}
		Services struct {
			Problem string
			Values  []string
		}
	}
}

type storage struct {
	ID, Path          string
	Used, Free        uint64
	Spare, Want, Have int
	ReadOnly          bool
	Work              string
}

// judge collects what is different, and what is wrong with the server for us.
type judge struct {
	said
	differences, wrong []string
}

func (j *judge) different(about, form string, values ...any) {
	j.differences = append(j.differences, about+": "+fmt.Sprintf(form, values...))
}

func (j *judge) bad(form string, values ...any) {
	j.wrong = append(j.wrong, fmt.Sprintf(form, values...))
}

func look() result {
	j := &judge{}
	text, err := ask("knurlos", "status")
	if err == nil {
		err = json.Unmarshal([]byte(text), &j.said)
	}
	if err != nil {
		return result{Time: time.Now(), Differences: []string{"KnurlOS: no answer: " + err.Error()}}
	}
	f := j.Facts
	for _, part := range []struct {
		name, problem string
		compare       func() error
	}{
		{"storages", f.Storages.Problem, j.storages},
		{"disks", f.Disks.Problem, j.disks},
		{"memory", f.Memory.Problem, j.memory},
		{"apps", f.Apps.Problem, j.apps},
		{"machines", f.Machines.Problem, j.machines},
		{"services", f.Services.Problem, j.services},
	} {
		if part.problem == "timeout" || part.problem == "unreadable" || part.problem == "reading" {
			j.bad("the %s are not read: %s", part.name, part.problem) // so KnurlOS must say this
			continue
		}
		if err := part.compare(); err != nil {
			j.different(part.name, "not compared, %v", err)
		}
	}
	j.findings()
	r := result{Time: j.Now, Differences: j.differences}
	for _, f := range j.Findings {
		r.Findings = append(r.Findings, strings.TrimSpace(f.Key+" "+f.About))
	}
	return r
}

// We see these in our way too. The other ones need the past, for example a disk
// that was here.
var seen = []string{"raid.missing", "raid.copying", "storage.readonly", "storage.full", "disk.failing", "disk.old", "app.failing", "app.sick", "apps.off", "service.failed"}

func (j *judge) findings() {
	if len(j.wrong) > 0 && len(j.Findings) == 0 {
		j.different("findings", "KnurlOS says that all is well, but %s", strings.Join(j.wrong, ", "))
	}
	for _, f := range j.Findings {
		if slices.Contains(seen, f.Key) && len(j.wrong) == 0 {
			j.different("findings", "KnurlOS says %s %s, but nothing is wrong", f.Key, f.About)
		}
	}
}

/* ---------- Disks ---------- */

type mounted struct{ Target, Source, UUID, FSType, Options string }

func findmnt(args ...string) (all []mounted, err error) {
	text, err := ask("findmnt", append([]string{"--json", "--list", "--types", "btrfs,ext4,xfs"}, args...)...)
	if err != nil {
		return nil, err
	}
	var out struct {
		FileSystems []struct {
			Target, Source, UUID, FSType string
			Options                      string `json:"fs-options"`
			Fstab                        string `json:"options"`
		}
	}
	err = json.Unmarshal([]byte(text), &out)
	for _, f := range out.FileSystems {
		all = append(all, mounted{f.Target, f.Source, f.UUID, f.FSType, f.Options + f.Fstab})
	}
	return all, err
}

func has(list, word string) bool { return slices.Contains(strings.Split(list, ","), word) }

func (j *judge) storages() error {
	mounts, err := findmnt("--output", "TARGET,SOURCE,UUID,FSTYPE,FS-OPTIONS")
	if err != nil {
		return err
	}
	wanted, _ := findmnt("--fstab", "--output", "TARGET,OPTIONS")
	mounts = slices.DeleteFunc(mounts, func(m mounted) bool {
		return m.Target == "/boot" || strings.HasPrefix(m.Target, "/boot/") || strings.HasPrefix(m.Source, "/dev/loop")
	})
	ids := map[string]bool{}
	for _, m := range mounts {
		if ids[m.UUID] {
			continue
		}
		ids[m.UUID] = true
		i := slices.IndexFunc(j.Facts.Storages.Values, func(s storage) bool { return s.ID == m.UUID })
		if i < 0 {
			j.different(m.Target, "KnurlOS does not know it, findmnt does")
			continue
		}
		ours := j.Facts.Storages.Values[i]

		text, err := ask("df", "--block-size=1", "--output=size,used,avail", m.Target)
		if err != nil {
			return err
		}
		var size, used, free uint64
		_, numbers, _ := strings.Cut(strings.TrimSpace(text), "\n")
		if _, err := fmt.Sscan(numbers, &size, &used, &free); err != nil {
			return fmt.Errorf("df: %w: %s", err, text)
		}
		if far(ours.Used, used, size/100) || far(ours.Free, free, size/100) {
			j.different(m.Target, "KnurlOS says %d used and %d free, df says %d and %d", ours.Used, ours.Free, used, free)
		}
		if float64(used) >= .85*float64(used+free) {
			j.bad("%s is almost full", m.Target)
		}

		only := has(m.Options, "ro") && !slices.ContainsFunc(wanted, func(w mounted) bool { return w.Target == m.Target && has(w.Options, "ro") })
		if ours.ReadOnly != only {
			j.different(m.Target, "KnurlOS says only to read: %v, findmnt says %v", ours.ReadOnly, only)
		}
		if only {
			j.bad("%s is only to read", m.Target)
		}

		c, err := copies(m)
		if err != nil {
			return err
		}
		if ours.Want != c.want || ours.Have != c.have || ours.Spare != c.spare || ours.Work != c.work {
			j.different(m.Target, "KnurlOS says %d of %d disks, %d can stop, work %q. The other way says %d of %d, %d can stop, work %q",
				ours.Have, ours.Want, ours.Spare, ours.Work, c.have, c.want, c.spare, c.work)
		}
		if c.have < c.want {
			j.bad("%s misses a disk", m.Target)
		}
	}
	for _, s := range j.Facts.Storages.Values {
		if !ids[s.ID] {
			j.different(s.Path, "KnurlOS shows it, findmnt does not")
		}
	}
	return nil
}

func far(a, b, most uint64) bool { return max(a, b)-min(a, b) > most }

// redundancy says how many disks hold the files: want is how many there should be,
// have is how many are there and complete, and spare is how many can stop now.
type redundancy struct {
	want, have, spare int
	work              string
}

// These know nothing about disks that are not under a mirror, a Btrfs or a LUKS.
var (
	total   = regexp.MustCompile(`Total devices (\d+)`)
	device  = regexp.MustCompile(`(?m)^\s*devid .* path (/dev/\S+)`)
	profile = regexp.MustCompile(`(?m)^(?:Data|Metadata|System|Data\+Metadata), ([A-Za-z0-9]+):`)
	below   = regexp.MustCompile(`(?m)^\s*device:\s+(/dev/\S+)`)
	number  = regexp.MustCompile(`\[(\d+)/(\d+)\]`)
	member  = regexp.MustCompile(`([a-z0-9]+)\[\d+\](\([A-Z]\))?`)
)

func copies(m mounted) (redundancy, error) {
	source, _, _ := strings.Cut(m.Source, "[") // a folder of a Btrfs
	if m.FSType != "btrfs" {
		return under(source)
	}
	list, err := ask("btrfs", "filesystem", "show", m.UUID)
	if err != nil {
		return redundancy{}, err
	}
	kinds, err := ask("btrfs", "filesystem", "df", m.Target)
	if err != nil {
		return redundancy{}, err
	}
	own := 9
	for _, k := range profile.FindAllStringSubmatch(kinds, -1) {
		n, ok := map[string]int{"single": 0, "DUP": 0, "RAID0": 0, "RAID1": 1, "RAID10": 1, "RAID5": 1, "RAID1C3": 2, "RAID6": 2, "RAID1C4": 3}[k[1]]
		if !ok {
			return redundancy{}, fmt.Errorf("btrfs: the word %s is new", k[1])
		}
		own = min(own, n)
	}
	n := total.FindStringSubmatch(list)
	if n == nil || own == 9 {
		return redundancy{}, fmt.Errorf("btrfs says %s %s", list, kinds)
	}
	should, _ := strconv.Atoi(n[1])
	all := redundancy{}
	weakest, there := 9, 0
	for _, d := range device.FindAllStringSubmatch(list, -1) {
		if real, err := filepath.EvalSymlinks(d[1]); err != nil || gone(filepath.Base(real)) {
			continue
		}
		one, err := under(d[1])
		if errors.Is(err, errOut) {
			continue
		}
		if err != nil {
			return one, err
		}
		all.want += one.want
		all.have += one.have
		if one.work != "" {
			all.work = one.work
		}
		weakest = min(weakest, one.spare)
		there++
	}
	all.want += should - there
	all.spare = max(0, (own-(should-there)+1)*(weakest+1)-1)
	return all, nil
}

var errOut = errors.New("the disk is out")

// under goes from a device down to the disks.
func under(path string) (redundancy, error) {
	real, err := filepath.EvalSymlinks(path)
	if err != nil {
		return redundancy{}, err
	}
	name := filepath.Base(real)
	switch {
	case strings.HasPrefix(name, "dm-"):
		text, err := ask("cryptsetup", "status", path)
		if err != nil {
			return redundancy{}, err
		}
		if d := below.FindStringSubmatch(text); d != nil {
			return under(d[1])
		}
		if strings.Contains(text, "device:  (null)") {
			return redundancy{}, errOut
		}
		return redundancy{}, fmt.Errorf("cryptsetup says %s", text)
	case strings.HasPrefix(name, "md"):
		return mirror(name)
	default:
		return redundancy{want: 1, have: 1}, nil
	}
}

func mirror(name string) (r redundancy, err error) {
	text, err := os.ReadFile("/proc/mdstat")
	if err != nil {
		return r, err
	}
	_, text2, ok := strings.Cut("\n"+string(text), "\n"+name+" : ")
	part, _, _ := strings.Cut(text2, "\n\n")
	first, _, _ := strings.Cut(part, "\n")
	n := number.FindStringSubmatch(part)
	// Before the first write there is one more word: active (auto-read-only) raid1.
	words := slices.DeleteFunc(strings.Fields(first), func(w string) bool { return strings.HasPrefix(w, "(") })
	if !ok || n == nil || len(words) < 2 {
		return r, fmt.Errorf("mdstat says %s", text)
	}
	r.want, _ = strconv.Atoi(n[1])
	r.have, _ = strconv.Atoi(n[2])
	for _, d := range member.FindAllStringSubmatch(first, -1) {
		if d[2] == "" && gone(d[1]) { // mdstat sees this only after the next write
			r.have--
		}
	}
	switch level, lost := words[1], r.want-r.have; level {
	case "raid1":
		r.spare = r.want - 1 - lost
	case "raid5":
		r.spare = 1 - lost
	case "raid6":
		r.spare = 2 - lost
	default:
		return r, fmt.Errorf("mdstat: %s is new", level)
	}
	r.spare = max(0, r.spare)
	switch {
	case strings.Contains(part, "recovery ="), strings.Contains(part, "resync ="):
		r.work = "copy"
	case strings.Contains(part, "check ="):
		r.work = "check"
	}
	return r, nil
}

// gone says that a disk was taken out while its RAID still names it.
func gone(name string) bool {
	_, err := os.Stat("/sys/class/block/" + name)
	return err != nil
}

var (
	serial      = regexp.MustCompile(`(?m)^Serial [Nn]umber:\s+(\S+)`)
	passed      = regexp.MustCompile(`(?m)^SMART overall-health self-assessment test result: (\S+)`)
	temperature = regexp.MustCompile(`(?m)^(?:Temperature:\s+(\d+) Celsius|194 \S+\s+(?:\S+\s+){7}(\d+)|190 \S+\s+(?:\S+\s+){7}(\d+))`)
	broken      = regexp.MustCompile(`(?m)^(?:\s*(?:5|197|198) \S+\s+(?:\S+\s+){7}|Media and Data Integrity Errors:\s+)(\d+)`)
)

func (j *judge) disks() error {
	folders, err := filepath.Glob("/sys/block/*/device")
	if err != nil {
		return err
	}
	var sizes, ours []uint64
	for _, d := range j.Facts.Disks.Values {
		ours = append(ours, d.Size)
	}
	for _, folder := range folders {
		name := filepath.Base(filepath.Dir(folder))
		text, err := ask("blockdev", "--getsize64", "/dev/"+name)
		size, _ := strconv.ParseUint(strings.TrimSpace(text), 10, 64)
		if strings.Contains(name, "boot") || size == 0 {
			continue
		}
		if err != nil {
			return err
		}
		sizes = append(sizes, size)
		// A result that is not 0 also tells about old faults. The text says enough.
		about, _ := ask("smartctl", "--nocheck=standby", "--info", "--health", "--attributes", "/dev/"+name)
		s := serial.FindStringSubmatch(about)
		if s == nil {
			continue // a card, a disk that sleeps, or one of a virtual machine
		}
		i := slices.IndexFunc(j.Facts.Disks.Values, func(d struct {
			ID, Serial string
			Size       uint64
			Locked     bool
		}) bool {
			return d.Serial == s[1]
		})
		if i < 0 {
			j.different("disk "+name, "smartctl knows the serial number %s, KnurlOS does not", s[1])
			continue
		}
		for _, f := range j.Findings {
			if f.Key == "disk.gone" && f.Values["serial"] == s[1] {
				j.different("disk "+name, "KnurlOS says that %s is gone, but smartctl reads it", s[1])
			}
		}
		h, ok := j.Facts.Health.Values[j.Facts.Disks.Values[i].ID]
		p := passed.FindStringSubmatch(about)
		if p == nil || h.Asleep || h.Problem != "" || j.Facts.Health.Problem != "" {
			continue // "unseen" is then a finding
		}
		temp := 0
		for _, t := range temperature.FindAllStringSubmatch(about, -1) {
			if n, _ := strconv.Atoi(t[1] + t[2] + t[3]); temp == 0 || strings.HasPrefix(t[0], "194") {
				temp = n
			}
		}
		parts := uint64(0)
		for _, b := range broken.FindAllStringSubmatch(about, -1) {
			n, _ := strconv.ParseUint(b[1], 10, 64)
			parts += n
		}
		if !ok || h.Failing != (p[1] != "PASSED") || h.Temp-temp > 3 || temp-h.Temp > 3 || h.Bad > 0 != (parts > 0) {
			j.different("disk "+name, "KnurlOS says %+v, smartctl says %s, %d degrees, %d bad parts", h, p[1], temp, parts)
		}
		if p[1] != "PASSED" || parts > 0 {
			j.bad("disk %s has faults", name)
		}
	}
	slices.Sort(sizes)
	slices.Sort(ours)
	if !slices.Equal(sizes, ours) {
		j.different("disks", "KnurlOS says %d, the kernel says %d", ours, sizes)
	}
	return nil
}

/* ---------- Memory, apps, machines, services ---------- */

func (j *judge) memory() error {
	text, err := ask("free", "--bytes")
	if err != nil {
		return err
	}
	var word string
	var total, used uint64
	_, line, _ := strings.Cut(text, "\n")
	if _, err := fmt.Sscan(line, &word, &total, &used); err != nil {
		return fmt.Errorf("free: %w", err)
	}
	if m := j.Facts.Memory.Values; m.Total != total || far(m.Used, used, total/20) {
		j.different("memory", "KnurlOS says %d of %d, free says %d of %d", m.Used, m.Total, used, total)
	}
	return nil
}

type box struct {
	Names         []string
	Labels        map[string]string
	State, Status string
}

// containers asks for what "docker ps --all" shows. Debian has that program in a
// package of its own, so it can be missing.
func containers() (all []box, err error) {
	client := http.Client{Timeout: 30 * time.Second, Transport: &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "unix", "/run/docker.sock")
		},
	}}
	answer, err := client.Get("http://docker/containers/json?all=true")
	if err != nil {
		return nil, err
	}
	defer answer.Body.Close()
	err = json.NewDecoder(answer.Body).Decode(&all)
	return all, err
}

var ended = regexp.MustCompile(`^Exited \((\d+)\)`)

func (j *judge) apps() error {
	ours := j.Facts.Apps
	if !running("docker") {
		if ours.Problem == "" {
			j.different("apps", "KnurlOS shows %d, but Docker does not run", len(ours.Values))
		}
		if ours.Problem == "off" {
			j.bad("Docker does not run")
		}
		return nil
	}
	boxes, err := containers()
	if err != nil {
		return err
	}
	type app struct{ boxes, on, restarting, sick, starting, faults int }
	theirs := map[string]*app{}
	for _, b := range boxes {
		id := b.Labels["com.docker.compose.project"]
		if id == "" {
			id = strings.TrimPrefix(b.Names[0], "/")
		}
		a := theirs[id]
		if a == nil {
			a = &app{}
			theirs[id] = a
		}
		a.boxes++
		switch code := ended.FindStringSubmatch(b.Status); {
		case b.State == "restarting":
			a.restarting++
		case b.State == "running":
			a.on++
			if strings.Contains(b.Status, "(unhealthy)") {
				a.sick++
			}
			if strings.Contains(b.Status, "(health: starting)") {
				a.starting++
			}
		case code != nil && !slices.Contains([]string{"0", "137", "143"}, code[1]):
			a.faults++
		}
	}
	for _, o := range ours.Values {
		a := theirs[o.ID]
		if a == nil {
			j.different("app "+o.ID, "KnurlOS shows it, docker ps does not")
			continue
		}
		delete(theirs, o.ID)
		var can []string
		switch {
		case a.restarting > 0:
			can = []string{"failing"}
			j.bad("%s starts again and again", o.ID)
		case a.sick > 0:
			can = []string{"sick", "failing", "stopped"}
			j.bad("%s is not well", o.ID)
		case a.on == 0 && a.faults == 0:
			can = []string{"off"}
		case a.on == 0:
			can = []string{"off", "stopped"} // docker ps does not say if a person stopped it
		case a.starting > 0:
			can = []string{"starting", "failing", "stopped"}
		case a.faults > 0:
			can = []string{"on", "stopped"}
		default:
			can = []string{"on"}
		}
		if !slices.Contains(can, o.State) || len(o.Containers) != a.boxes {
			j.different("app "+o.ID, "KnurlOS says %s with %d containers, docker ps says %s with %d", o.State, len(o.Containers), strings.Join(can, " or "), a.boxes)
		}
	}
	for id := range theirs {
		j.different("app "+id, "docker ps shows it, KnurlOS does not")
	}
	return nil
}

func (j *judge) machines() error {
	if !running("libvirtd") && !running("virtqemud") {
		return nil
	}
	list := func(args ...string) ([]string, error) {
		text, err := ask("virsh", append([]string{"--readonly", "--connect", "qemu:///system", "list", "--name"}, args...)...)
		names := strings.FieldsFunc(text, func(r rune) bool { return r == '\n' })
		return names, err
	}
	all, err := list("--all")
	if err != nil {
		return err
	}
	on, err := list()
	if err != nil {
		return err
	}
	var ours, oursOn []string
	for _, m := range j.Facts.Machines.Values {
		ours = append(ours, m.Name)
		if m.On {
			oursOn = append(oursOn, m.Name)
		}
	}
	for _, l := range [][]string{all, on, ours, oursOn} {
		slices.Sort(l)
	}
	if !slices.Equal(all, ours) || !slices.Equal(on, oursOn) {
		j.different("machines", "KnurlOS says %q, on: %q. virsh says %q, on: %q", ours, oursOn, all, on)
	}
	return nil
}

func (j *judge) services() error {
	text, err := ask("systemctl", "--failed", "--plain", "--no-legend", "--type=service")
	if err != nil {
		return err
	}
	jobs := map[string]string{}
	for _, job := range j.Facts.Jobs.Values {
		jobs[job.ID] = job.Result
	}
	var failed []string
	for line := range strings.Lines(text) {
		id := strings.Fields(line)[0]
		name := strings.TrimSuffix(id, ".service")
		failed = append(failed, name)
		if result, ok := jobs[id]; ok && result != "failed" && result != "running" {
			j.different("job "+name, "KnurlOS says %s, systemctl says failed", result)
		} else if !ok && !slices.Contains(j.Facts.Services.Values, name) && name != "smartmontools" {
			j.different("service "+name, "systemctl says failed, KnurlOS does not show it")
		} else if !ok && name != "smartmontools" {
			j.bad("%s failed", name)
		}
	}
	for _, name := range j.Facts.Services.Values {
		if !slices.Contains(failed, name) {
			j.different("service "+name, "KnurlOS says failed, systemctl does not")
		}
	}
	// After a restart systemctl knows nothing about a job, but the log does.
	for id, result := range jobs {
		if !strings.HasSuffix(id, ".service") || result != "ok" && result != "failed" {
			continue
		}
		last, err := ask("journalctl", "--quiet", "--unit", id, "--output=cat", "--lines=1", "--grep=^"+regexp.QuoteMeta(id)+": (Failed with result|Deactivated successfully|Skipped)")
		if err != nil || last == "" {
			continue // the log does not go back so far
		}
		if strings.Contains(last, "Failed") != (result == "failed") {
			j.different("job "+id, "KnurlOS says %s, the log says %s", result, strings.TrimSpace(last))
		}
	}
	return nil
}
