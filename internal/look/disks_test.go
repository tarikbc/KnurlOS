package look

import (
	"context"
	"math"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

const (
	diskA = "0x5000000000000a01"
	diskB = "0x5000000000000a02"
)

func disksOf(t *testing.T, root string) ([]Storage, []Disk) {
	t.Helper()
	storages, disks := Disks(context.Background(), root)
	if storages.Problem != "" || disks.Problem != "" {
		t.Fatalf("storages %q, disks %q", storages.Problem, disks.Problem)
	}
	if storages.At.IsZero() || disks.At.IsZero() {
		t.Error("no time")
	}
	return storages.Values, disks.Values
}

// dataOf gives the one storage that is not the system.
func dataOf(t *testing.T, root string) Storage {
	t.Helper()
	storages, _ := disksOf(t, root)
	if len(storages) != 2 || storages[0].System || !storages[1].System {
		t.Fatalf("not one storage and the system: %+v", storages)
	}
	return storages[0]
}

func TestSpare(t *testing.T) {
	for _, c := range []struct {
		name, server string
		change       []string
		spare        int
	}{
		{"two copies by md", "md-btrfs", nil, 1},
		{"one of two is broken", "md-degraded", nil, 0},
		{"two copies by Btrfs, on LUKS", "luks-btrfs", nil, 1},
		{"one of two is missing", "btrfs-missing", nil, 0},
		{"some files have one copy", "btrfs-two-profiles", nil, 0},
		{"the lists of Btrfs have one copy", "luks-btrfs", []string{"allocation/metadata/raid1/", "allocation/metadata/dup/"}, 0},
		{"one disk", "one-ext4", nil, 0},
		{"three copies", "four-disks", nil, 2},
		{"md raid0", "md-btrfs", []string{"level --\nraid1", "level --\nraid0"}, 0},
		{"md raid6", "md-btrfs", []string{"level --\nraid1", "level --\nraid6"}, 2},
		{"an unknown md", "md-btrfs", []string{"level --\nraid1", "level --\nraid77"}, -1},
		{"normal LVM", "one-ext4", []string{`"kname": "sda1", "maj:min": "8:1", "type": "part"`, `"kname": "sda1", "maj:min": "8:1", "type": "lvm"`}, 0},
		{"something that we do not know", "luks-btrfs", []string{`"type": "crypt"`, `"type": "dm"`}, -1},
		{"an unknown profile", "luks-btrfs", []string{"allocation/data/raid1/", "allocation/data/raid9/"}, -1},
		{"md lost a disk and did not see it", "md-btrfs", []string{"dev-sdb1/", "dev-sdz1/"}, 0},
		{"both copies are on one disk", "md-btrfs", []string{`"kname": "sdb", "maj:min": "8:16"`, `"kname": "sda", "maj:min": "8:0"`}, 0},
	} {
		t.Run(c.name, func(t *testing.T) {
			if got := dataOf(t, server(t, c.server, c.change...)).Spare; got != c.spare {
				t.Errorf("spare %d, want %d", got, c.spare)
			}
		})
	}
}

// LVM that keeps copies by itself has hidden volumes below it. We cannot count them.
func TestSpareOfLVMWithCopies(t *testing.T) {
	root := server(t, "one-ext4",
		`"kname": "sda1", "maj:min": "8:1", "type": "part"`, `"kname": "dm-0", "maj:min": "253:0", "type": "lvm"`,
		`"fstype": "ext4", "label": null, "uuid": "e4000000-0000-4000-8000-0000000000e4"}`,
		`"fstype": null, "label": null, "uuid": null, "children": [{"name": "vg-films", "kname": "dm-4", "maj:min": "8:1", "type": "lvm", "size": 1, "fstype": "ext4", "uuid": "e4000000-0000-4000-8000-0000000000e4"}]}`)
	if got := dataOf(t, root).Spare; got != -1 {
		t.Errorf("spare %d, want -1", got)
	}
}

func TestOneStorageThreeMounts(t *testing.T) {
	s := dataOf(t, server(t, "md-btrfs"))
	if s.Path != "/media/data" || s.Name != "data" || s.Kind != "btrfs" || !s.Fixed || s.ReadOnly || s.Work != "" {
		t.Errorf("%+v", s)
	}
	if want := []string{diskA, diskB}; !slices.Equal(s.Disks, want) {
		t.Errorf("disks %q, want %q", s.Disks, want)
	}
	if want := []string{"md RAID 1", "Btrfs"}; !slices.Equal(s.Layers, want) {
		t.Errorf("layers %q, want %q", s.Layers, want)
	}
}

func TestLayers(t *testing.T) {
	for name, want := range map[string][]string{
		"luks-btrfs": {"LUKS", "Btrfs raid1"},
		"four-disks": {"Btrfs raid1c3"},
		"one-ext4":   {"ext4"},
	} {
		if got := dataOf(t, server(t, name)).Layers; !slices.Equal(got, want) {
			t.Errorf("%s: %q, want %q", name, got, want)
		}
	}
}

func TestWantAndHave(t *testing.T) {
	for _, c := range []struct {
		server     string
		change     []string
		want, have int
	}{
		{"md-btrfs", nil, 2, 2},
		{"md-degraded", nil, 2, 1},
		{"btrfs-missing", nil, 2, 1},
		{"four-disks", nil, 4, 4},
		{"one-ext4", nil, 1, 1},
		{"md-btrfs", []string{"dev-sdb1/", "dev-sdz1/"}, 2, 1}, // it is gone, and md did not see it
	} {
		s := dataOf(t, server(t, c.server, c.change...))
		if s.Want != c.want || s.Have != c.have {
			t.Errorf("%s: want %d and have %d, not %d and %d", c.server, s.Want, s.Have, c.want, c.have)
		}
	}
}

// A disk that comes back after Btrfs went on without it holds old files.
func TestDiskThatCameBack(t *testing.T) {
	s := dataOf(t, server(t, "btrfs-two-profiles",
		"devices/sdb1/", "devices/sdz1/", "allocation/data/single/total_bytes --\n1073741824", "allocation/data/single/total_bytes --\n0"))
	if s.Want != 2 || s.Have != 1 || s.Spare != 0 || len(s.Disks) != 2 {
		t.Errorf("%+v", s)
	}
}

func TestCopyIsShown(t *testing.T) {
	for _, c := range []struct {
		action, done string
		work         string
		part         float64
	}{
		{"recover", "4000 / 10000", "copy", .4},
		{"resync", "none", "copy", 0},
		{"check", "2500 / 10000", "check", .25},
		{"repair", "delayed", "check", 0},
		{"idle", "none", "", 0},
		{"check", "0 / 0", "check", 0},
	} {
		root := server(t, "md-degraded", "dev-sdb1/state --\nfaulty", "dev-sdb1/state --\nspare")
		put(t, root, "sys/block/md0/md/sync_action", c.action+"\n")
		put(t, root, "sys/block/md0/md/sync_completed", c.done+"\n")
		s := dataOf(t, root)
		if s.Work != c.work || s.Done != c.part {
			t.Errorf("%s %s: work %q, done %v", c.action, c.done, s.Work, s.Done)
		}
		// The disk that gets the copy is part of the storage, but it is not complete.
		if len(s.Disks) != 2 || s.Have != 1 || s.Spare != 0 {
			t.Errorf("%s: %+v", c.action, s)
		}
	}
}

func TestNamesStay(t *testing.T) {
	_, first := disksOf(t, server(t, "md-btrfs"))
	_, second := disksOf(t, server(t, "md-btrfs", "sda", "sdb", "sdb", "sda"))
	if len(first) != 3 || len(second) != 3 {
		t.Fatalf("%d and %d disks", len(first), len(second))
	}
	for i := range first {
		if first[i].ID != second[i].ID || first[i].Serial != second[i].Serial {
			t.Errorf("place %d: %+v is now %+v", i, first[i], second[i])
		}
	}
	if first[1].Device == second[1].Device {
		t.Error("the test did not change the order")
	}
}

func TestDiskIDs(t *testing.T) {
	_, disks := disksOf(t, server(t, "md-btrfs",
		`"serial": "EX7KD2", "wwn": "`+diskA+`"`, `"serial": "SAME", "wwn": null`,
		`"serial": "EX9PX4", "wwn": "`+diskB+`"`, `"serial": "SAME", "wwn": null`))
	var ids []string
	for _, d := range disks {
		ids = append(ids, d.ID)
	}
	if want := []string{"CARD64 0x1a2b3c4d", "EXAMPLE HDD12 SAME", "EXAMPLE HDD12 SAME 2"}; !slices.Equal(ids, want) {
		t.Errorf("%q, want %q", ids, want)
	}
}

func TestLockedDisk(t *testing.T) {
	storages, disks := disksOf(t, server(t, "luks-closed"))
	if len(storages) != 1 || !storages[0].System {
		t.Errorf("%+v", storages)
	}
	for _, d := range disks {
		if d.Locked != (d.Kind == "hdd") {
			t.Errorf("%+v", d)
		}
	}
	_, disks = disksOf(t, server(t, "luks-btrfs"))
	for _, d := range disks {
		if d.Locked {
			t.Errorf("open, but %+v", d)
		}
	}
}

func TestSystemDisk(t *testing.T) {
	storages, disks := disksOf(t, server(t, "plain"))
	if len(storages) != 1 || len(disks) != 1 {
		t.Fatalf("%+v %+v", storages, disks)
	}
	s, d := storages[0], disks[0]
	if !s.System || s.Path != "/" || s.Name != "" || !s.Fixed || !slices.Equal(s.Disks, []string{d.ID}) {
		t.Errorf("%+v", s)
	}
	if d.Kind != "card" || d.Outside || d.Model != "CARD64" || d.Size != 62e9 {
		t.Errorf("%+v", d)
	}
	if s.Used != 1513672*4096 || s.Free != 11718750*4096 {
		t.Errorf("used %d, free %d", s.Used, s.Free)
	}
}

func TestOutsideDisk(t *testing.T) {
	root := server(t, "usb", "ext4 /dev/sda1", "ext4 /dev/root") // then only the number says which one it is
	s := dataOf(t, root)
	if s.Path != "/media/usb disk" || s.Name != "Holiday photos" || s.Fixed || s.ReadOnly {
		t.Errorf("%+v", s)
	}
	_, disks := disksOf(t, root)
	if len(disks) != 2 { // and not the card reader without a card
		t.Fatalf("%+v", disks)
	}
	for _, d := range disks {
		if d.Outside != (d.Kind == "hdd") {
			t.Errorf("%+v", d)
		}
	}
}

func TestDiskKinds(t *testing.T) {
	for change, want := range map[string]string{
		`"rota": true, "tran": "sata"`:  "hdd",
		`"rota": false, "tran": "sata"`: "ssd",
		`"rota": false, "tran": "nvme"`: "nvme",
	} {
		_, disks := disksOf(t, server(t, "one-ext4", `"rota": true, "tran": "sata"`, change))
		if got := disks[slices.IndexFunc(disks, func(d Disk) bool { return d.Device == "sda" })].Kind; got != want {
			t.Errorf("%s: %q, want %q", change, got, want)
		}
	}
}

func TestReadOnly(t *testing.T) {
	const mount, fstab = "/media/films rw,relatime shared:9 - ext4 /dev/sda1 rw", "/media/films ext4 defaults"
	for _, c := range []struct {
		name, mount, fstab string
		want               bool
	}{
		{"after a fault", "/media/films rw,relatime shared:9 - ext4 /dev/sda1 ro", fstab, true},
		{"only for our service", "/media/films ro,relatime shared:9 - ext4 /dev/sda1 rw", fstab, false},
		{"as fstab asks", "/media/films ro,relatime shared:9 - ext4 /dev/sda1 ro", "/media/films ext4 noatime,ro", false},
		{"an option that only starts like it", "/media/films rw,relatime shared:9 - ext4 /dev/sda1 rw,rouser", fstab, false},
	} {
		if got := dataOf(t, server(t, "one-ext4", mount, c.mount, fstab, c.fstab)).ReadOnly; got != c.want {
			t.Errorf("%s: %v", c.name, got)
		}
	}
}

// Btrfs with 10 % that nobody can write: 9 used and 1 free of 12 is 90 % full.
func TestHowFull(t *testing.T) {
	if got := dataOf(t, server(t, "one-ext4")).Full(); math.Abs(got-.9) > .001 {
		t.Errorf("%v, want 0.9", got)
	}
	if got := (Storage{}).Full(); got != 0 {
		t.Errorf("an empty one: %v", got)
	}
}

func TestBtrfsFaults(t *testing.T) {
	const good = "devinfo/2/error_stats --\nwrite_errs 0\nread_errs 0"
	const bad = "devinfo/2/error_stats --\nwrite_errs 3\nread_errs 4"
	if got := dataOf(t, server(t, "luks-btrfs")).Faults; len(got) != 0 {
		t.Errorf("no fault, but %v", got)
	}
	if got := dataOf(t, server(t, "luks-btrfs", good, bad)).Faults; len(got) != 1 || got[diskB] != 7 {
		t.Errorf("%v, want 7 on the second disk", got)
	}
	// Below one device of Btrfs are two disks: nobody knows which one it was.
	one := func(s string) string { return "devinfo/1" + s[len("devinfo/2"):] }
	if got := dataOf(t, server(t, "md-btrfs", one(good), one(bad))).Faults; len(got) != 1 || got[""] != 7 {
		t.Errorf("%v, want 7 without a disk", got)
	}
}

// Another file system on the same path hides the first one. Its space would be
// the space of the other one.
func TestHiddenMount(t *testing.T) {
	root := server(t, "one-ext4")
	put(t, root, "proc/self/mountinfo", "22 1 179:2 / / rw - ext4 /dev/mmcblk0p2 rw\n30 22 8:1 / /media/films rw - ext4 /dev/sda1 rw\n31 30 179:2 / /media/films rw - ext4 /dev/mmcblk0p2 rw\n")
	if storages, _ := disksOf(t, root); len(storages) != 1 || !storages[0].System {
		t.Errorf("%+v", storages)
	}
}

func TestNoDiskInfo(t *testing.T) {
	for name, text := range map[string]string{"broken": `{"blockdevices": [{`, "empty": "", "another form": `{"blockdevices": "none"}`} {
		root := server(t, "plain")
		put(t, root, "lsblk", text)
		storages, disks := Disks(context.Background(), root)
		if storages.Problem != Unreadable || disks.Problem != Unreadable || storages.Values != nil || disks.Values != nil {
			t.Errorf("%s: %+v %+v", name, storages, disks)
		}
	}
	root := server(t, "plain")
	if err := os.Remove(filepath.Join(root, "lsblk")); err != nil {
		t.Fatal(err)
	}
	if storages, disks := Disks(context.Background(), root); storages.Problem != Unreadable || disks.Problem != Unreadable {
		t.Errorf("missing: %+v %+v", storages, disks)
	}
	// Without the list of mounts the disks are still known.
	root = server(t, "plain")
	if err := os.Remove(filepath.Join(root, "proc/self/mountinfo")); err != nil {
		t.Fatal(err)
	}
	if storages, disks := Disks(context.Background(), root); storages.Problem != Unreadable || disks.Problem != "" || len(disks.Values) != 1 {
		t.Errorf("no mounts: %+v %+v", storages, disks)
	}
}
