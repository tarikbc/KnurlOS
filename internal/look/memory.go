package look

import (
	"errors"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Memories reads how much memory is in use. What the kernel only keeps for speed
// counts as free.
func Memories(root string) Part[Memory] {
	now, m := time.Now(), Memory{}
	for line := range strings.Lines(source(root).text("proc/meminfo")) {
		f := strings.Fields(line)
		if len(f) < 2 {
			continue
		}
		n, _ := strconv.ParseUint(f[1], 10, 64)
		switch f[0] {
		case "MemTotal:":
			m.Total = n << 10
		case "MemAvailable:":
			m.Free = n << 10
		}
	}
	if m.Total == 0 || m.Free > m.Total {
		return newPart(now, m, errors.New("no memory in /proc/meminfo"))
	}
	m.Used = m.Total - m.Free
	return newPart(now, m, nil)
}

// memoryOf gives the memory of the whole group of a process: an app or a machine.
func (s source) memoryOf(pid int) uint64 {
	if pid <= 0 {
		return 0
	}
	_, group, _ := strings.Cut(s.text("proc/"+strconv.Itoa(pid)+"/cgroup"), "0::")
	// An app or machine can make its own groups below its scope.
	if i := strings.Index(group, ".scope/"); i >= 0 {
		group = group[:i+len(".scope")]
	}
	if group == "" || group == "/" {
		return 0
	}
	used, _ := strconv.ParseUint(s.text("sys/fs/cgroup"+group+"/memory.current"), 10, 64)
	for line := range strings.Lines(s.text("sys/fs/cgroup" + group + "/memory.stat")) {
		if f := strings.Fields(line); len(f) == 2 && f[0] == "inactive_file" {
			old, _ := strconv.ParseUint(f[1], 10, 64)
			used -= min(used, old)
		}
	}
	return used
}

// Machines reads the virtual machines from the files of libvirt. libvirt itself is
// not asked, because a question starts it.
func Machines(root string) Part[[]Machine] {
	now, s := time.Now(), source(root)
	files, err := os.ReadDir(s.path("etc/libvirt/qemu"))
	if errors.Is(err, os.ErrNotExist) {
		return Part[[]Machine]{At: now, Problem: Absent}
	}
	machines := []Machine{}
	for _, f := range files {
		name, ok := strings.CutSuffix(f.Name(), ".xml")
		if !ok || f.IsDir() {
			continue
		}
		m, pid := Machine{Name: name}, s.number("run/libvirt/qemu/"+name+".pid")
		if pid > 0 {
			program := s.text("proc/" + strconv.Itoa(pid) + "/comm")
			m.On = strings.HasPrefix(program, "qemu") || strings.HasPrefix(program, "kvm")
		}
		if m.On {
			m.Memory = s.memoryOf(pid)
		}
		machines = append(machines, m)
	}
	slices.SortFunc(machines, func(a, b Machine) int { return strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)) })
	return newPart(now, machines, err)
}
