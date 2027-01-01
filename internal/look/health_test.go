package look

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

var twoDisks = []Disk{{ID: "a", Kind: "hdd", Device: "sda"}, {ID: "card", Kind: "card", Device: "mmcblk0"}}

const goodDisk = `{"smart_status": {"passed": true}, "ata_smart_attributes": {"table": [
	{"id": 5, "raw": {"value": 0}}, {"id": 194, "raw": {"value": 36}}, {"id": 197, "raw": {"value": 0}}, {"id": 198, "raw": {"value": 0}}]},
	"power_on_time": {"hours": 1204}, "temperature": {"current": 36}}`

func TestDiskIsNotWoken(t *testing.T) {
	dir := programs(t, map[string]string{"smartctl": `echo "$*" >>asked; echo '{"smartctl": {"exit_status": 3}}'; exit 3`})
	got := HealthOf(context.Background(), twoDisks)
	if h, ok := got.Values["a"]; !ok || h != (Health{Asleep: true}) || got.Problem != "" {
		t.Errorf("%+v", got)
	}
	asked := lines(t, filepath.Join(dir, "asked"))
	if len(asked) != 1 || !strings.Contains(asked[0], "--nocheck=standby,3") || !strings.HasSuffix(asked[0], " /dev/sda") {
		t.Errorf("asked %q", asked)
	}
}

func TestHealthValues(t *testing.T) {
	for _, c := range []struct {
		name, kind, json, exit string
		want                   Health
		none                   bool
	}{
		{"good", "hdd", goodDisk, "0", Health{Temp: 36, TempLimit: 55, Hours: 1204}, false},
		{"8 parts wait for a repair", "hdd", strings.Replace(goodDisk, `197, "raw": {"value": 0`, `197, "raw": {"value": 8`, 1), "0", Health{Temp: 36, TempLimit: 55, Hours: 1204, Bad: 8}, false},
		// 197 and 198 count the same parts.
		{"the same 8 parts two times, and 3 that are replaced", "hdd", strings.NewReplacer(`197, "raw": {"value": 0`, `197, "raw": {"value": 8`, `198, "raw": {"value": 0`, `198, "raw": {"value": 8`, `5, "raw": {"value": 0`, `5, "raw": {"value": 3`).Replace(goodDisk), "0", Health{Temp: 36, TempLimit: 55, Hours: 1204, Bad: 11}, false},
		{"it says that it will fail", "hdd", strings.Replace(goodDisk, "true", "false", 1), "8", Health{Temp: 36, TempLimit: 55, Hours: 1204, Failing: true}, false},
		{"NVMe", "nvme", `{"smart_status": {"passed": true}, "nvme_smart_health_information_log": {"media_errors": 2}, "temperature": {"current": 48, "op_limit_max": 84}, "power_on_time": {"hours": 9}}`, "0", Health{Temp: 48, TempLimit: 84, Hours: 9, Bad: 2}, false},
		{"no temperature", "ssd", `{"smart_status": {"passed": true}}`, "0", Health{TempLimit: 70}, false},
		{"a USB case that smartctl does not know", "hdd", `{"smartctl": {"exit_status": 1}}`, "1", Health{}, true},
		{"a disk without these values", "ssd", `{"smart_support": {"available": false}}`, "4", Health{}, true},
		{"it does not answer", "hdd", `{"smartctl": {"exit_status": 2}}`, "2", Health{Problem: Unreadable}, false},
		{"not JSON", "hdd", `smartctl 7.4`, "0", Health{Problem: Unreadable}, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir := programs(t, map[string]string{"smartctl": "cat answer; exit " + c.exit})
			put(t, dir, "answer", c.json)
			got := HealthOf(context.Background(), []Disk{{ID: "a", Kind: c.kind, Device: "sda"}})
			if h, ok := got.Values["a"]; h != c.want || ok == c.none {
				t.Errorf("%+v, want %+v", got.Values, c.want)
			}
		})
	}
}

// Some USB boxes and RAID controllers do not let these questions through. This is no
// fault, and nobody can correct it, so the panel must not say it for ever.
func TestNoWayToAsk(t *testing.T) {
	const controller = `{"smartctl": {"exit_status": 2, "messages": [{"string": "Smartctl open device: /dev/sda failed: DELL or MegaRaid controller, please try adding '-d megaraid,N'", "severity": "error"}]}}`
	const silent = `{"smartctl": {"exit_status": 2, "messages": [{"string": "Read Device Identity failed: scsi error unsupported field in scsi command", "severity": "error"}]}}`
	const broken = `{"smartctl": {"exit_status": 2, "messages": [{"string": "Read Device Identity failed: Input/output error", "severity": "error"}]}}`
	for _, c := range []struct {
		name, json string
		outside    bool
		want       string
		none       bool
	}{
		{"a RAID controller", controller, false, "", true},
		{"a USB box", silent, true, "", true},
		{"a disk that does not answer", broken, false, Unreadable, false},
	} {
		dir := programs(t, map[string]string{"smartctl": "cat answer; exit 2"})
		put(t, dir, "answer", c.json)
		got := HealthOf(context.Background(), []Disk{{ID: "a", Kind: "hdd", Device: "sda", Outside: c.outside}})
		if h, ok := got.Values["a"]; ok == c.none || h.Problem != c.want {
			t.Errorf("%s: %+v", c.name, got.Values)
		}
	}
}

func TestMemoryCardHasNoHealth(t *testing.T) {
	programs(t, map[string]string{"smartctl": "echo x; exit 2"})
	if got := HealthOf(context.Background(), []Disk{{ID: "a", Kind: "sd", Device: "mmcblk0", Outside: true}}); len(got.Values) != 0 {
		t.Errorf("%+v", got.Values)
	}
}

func TestHealthTogether(t *testing.T) {
	dir := programs(t, map[string]string{"smartctl": `case "$*" in *sdd) exec sleep 30;; esac; sleep 1; cat answer`})
	put(t, dir, "answer", goodDisk)
	ctx, stop := context.WithTimeout(context.Background(), 3*time.Second)
	defer stop()
	start := time.Now()
	got := HealthOf(ctx, []Disk{{ID: "a", Kind: "hdd", Device: "sda"}, {ID: "b", Kind: "hdd", Device: "sdb"}, {ID: "c", Kind: "hdd", Device: "sdc"}, {ID: "d", Kind: "hdd", Device: "sdd"}})
	if took := time.Since(start); took > 3900*time.Millisecond {
		t.Errorf("it took %v", took)
	}
	for id, h := range got.Values {
		if want := map[bool]string{true: Timeout}[id == "d"]; h.Problem != want || want == "" && h.Temp != 36 {
			t.Errorf("%s: %+v", id, h)
		}
	}
	if len(got.Values) != 4 {
		t.Errorf("%+v", got.Values)
	}
}

// A disk that dies can hold a program so that nothing ends it.
func TestStuckProgram(t *testing.T) {
	kill = func(*os.Process) {}
	defer func() { kill = killNow }()
	dir := programs(t, map[string]string{"smartctl": `echo x >>starts; exec sleep 2`})
	disks := []Disk{{ID: "a", Kind: "hdd", Device: "sdstuck"}}
	for range 21 {
		ctx, stop := context.WithTimeout(context.Background(), 300*time.Millisecond)
		if got := HealthOf(ctx, disks).Values["a"]; got.Problem != Timeout {
			t.Errorf("%+v", got)
		}
		stop()
	}
	if n := len(lines(t, filepath.Join(dir, "starts"))); n != 1 {
		t.Errorf("%d programs started", n)
	}
	if !Hangs() {
		t.Error("a program hangs, and nobody knows it")
	}
	// When it ends at last, the disk is asked again.
	time.Sleep(2500 * time.Millisecond)
	if Hangs() {
		t.Error("it ended")
	}
	programs(t, map[string]string{"smartctl": "echo '" + goodDisk + "'"})
	if got := HealthOf(context.Background(), disks).Values["a"]; got.Temp != 36 {
		t.Errorf("after the end: %+v", got)
	}
}

func TestMemories(t *testing.T) {
	root := t.TempDir()
	put(t, root, "proc/meminfo", "MemTotal:       16000 kB\nMemFree:          500 kB\nMemAvailable:    9000 kB\nBuffers: 1 kB\n")
	got := Memories(root)
	if want := (Memory{Total: 16000 << 10, Used: 7000 << 10, Free: 9000 << 10}); got.Values != want || got.Problem != "" {
		t.Errorf("%+v", got)
	}
	if got := Memories(t.TempDir()); got.Problem != Unreadable {
		t.Errorf("%+v", got)
	}
}

func TestMachines(t *testing.T) {
	if got := Machines(t.TempDir()); got.Problem != Absent {
		t.Errorf("without libvirt: %+v", got)
	}
	root := t.TempDir()
	for name, text := range map[string]string{
		"etc/libvirt/qemu/Debian test.xml": "", "etc/libvirt/qemu/windows.xml": "", "etc/libvirt/qemu/old.xml": "", "etc/libvirt/qemu/other.xml": "",
		"etc/libvirt/qemu/networks/default.xml": "",
		"run/libvirt/qemu/Debian test.pid":      "701", "proc/701/comm": "qemu-system-x86\n", "proc/701/cgroup": "0::/machine.slice/machine-qemu\\x2d1.scope/libvirt/emulator\n",
		"sys/fs/cgroup/machine.slice/machine-qemu\\x2d1.scope/memory.current": "3000\n",
		"sys/fs/cgroup/machine.slice/machine-qemu\\x2d1.scope/memory.stat":    "anon 5\ninactive_file 1000\nactive_file 7\n",
		"run/libvirt/qemu/old.pid": "702",
		// Another program has the number of a machine that is gone.
		"run/libvirt/qemu/other.pid": "703", "proc/703/comm": "bash\n",
	} {
		put(t, root, name, text)
	}
	got := Machines(root)
	want := []Machine{{Name: "Debian test", On: true, Memory: 2000}, {Name: "old"}, {Name: "other"}, {Name: "windows"}}
	if len(got.Values) != len(want) || got.Problem != "" {
		t.Fatalf("%+v", got)
	}
	for i := range want {
		if got.Values[i] != want[i] {
			t.Errorf("%+v, want %+v", got.Values[i], want[i])
		}
	}
}
