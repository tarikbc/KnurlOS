package look

import (
	"context"
	"errors"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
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

// md and Btrfs write down how many disks they have. For LVM we only count the ones
// that are here, so a disk that is pulled out of it is missing in our count too.
func TestWhoCountsTheDisks(t *testing.T) {
	for name, want := range map[string]bool{"md-btrfs": true, "luks-btrfs": true, "four-disks": true, "one-ext4": true, "lvm": false} {
		if got := dataOf(t, server(t, name)).Counted; got != want {
			t.Errorf("%s: %v, want %v", name, got, want)
		}
	}
	if s := dataOf(t, server(t, "lvm")); s.Want != 2 || s.Have != 2 || len(s.Disks) != 2 || s.Spare != 0 {
		t.Errorf("%+v", s)
	}
}

// Files that had one copy on a disk that is gone are lost. To say that they are
// safe is the worst that the panel can do.
func TestLost(t *testing.T) {
	for _, c := range []struct {
		name, server string
		change       []string
		lost         bool
		spare        int
	}{
		{"all is here", "md-btrfs", nil, false, 1},
		{"one of two copies", "md-degraded", nil, false, 0},
		{"one of two copies by Btrfs", "btrfs-missing", nil, false, 0},
		{"the files have one copy, only the lists have two", "btrfs-missing", []string{"allocation/data/raid1/", "allocation/data/single/"}, true, 0},
		{"raid0", "md-degraded", []string{"level --\nraid1", "level --\nraid0"}, true, 0},
		{"raid5 without two disks", "md-degraded", []string{"level --\nraid1", "level --\nraid5", "raid_disks --\n2", "raid_disks --\n3"}, true, 0},
		{"raid6 without two disks", "md-degraded", []string{"level --\nraid1", "level --\nraid6", "raid_disks --\n2", "raid_disks --\n3"}, false, 0},
		// Two of four can stop if they are not a pair. md does not say which ones are.
		{"raid10 without two disks", "md-btrfs", []string{"level --\nraid1", "level --\nraid10", "raid_disks --\n2", "raid_disks --\n4"}, false, -1},
		{"raid10 without three disks", "md-degraded", []string{"level --\nraid1", "level --\nraid10", "raid_disks --\n2", "raid_disks --\n4"}, true, 0},
	} {
		if s := dataOf(t, server(t, c.server, c.change...)); s.Lost != c.lost || s.Spare != c.spare {
			t.Errorf("%s: lost %v, spare %d, not %v and %d (%d of %d)", c.name, s.Lost, s.Spare, c.lost, c.spare, s.Have, s.Want)
		}
	}
	// Btrfs with one disk left writes new files with one copy, on the disk that is
	// here. So with both kinds of files nobody knows if some are lost.
	root := server(t, "btrfs-missing")
	put(t, root, "sys/fs/btrfs/d47a0000-0000-4000-8000-0000000000d1/allocation/data/single/total_bytes", "1073741824\n")
	if s := dataOf(t, root); s.Lost || s.Spare != -1 {
		t.Errorf("new files with one copy: lost %v, spare %d", s.Lost, s.Spare)
	}
}

// The list of mounts names one device of a Btrfs. This one can be the disk that is
// pulled out. Linux keeps the LUKS device above it, without a disk.
func TestTheNamedDiskIsGone(t *testing.T) {
	text, err := os.ReadFile("testdata/luks-btrfs.txt")
	if err != nil {
		t.Fatal(err)
	}
	from, to := strings.Index(string(text), `  {"name": "sda"`), strings.Index(string(text), `  {"name": "sdb"`)
	without := string(text[:from]) + "%s" + string(text[to:])
	for name, line := range map[string]string{
		"the LUKS device stays":       `{"name": "data1", "kname": "dm-0", "maj:min": "253:0", "type": "crypt", "size": 12000000000000, "fstype": "btrfs", "label": "data", "uuid": "d47a0000-0000-4000-8000-0000000000d1"},`,
		"and nobody knows what it is": `{"name": "data1", "kname": "dm-0", "maj:min": "253:0", "type": "crypt", "size": 12000000000000, "fstype": null, "label": null, "uuid": null},`,
		"lsblk does not show it":      "",
	} {
		root := unpack(t, strings.Replace(strings.Replace(without, "%s", line, 1), "-- sys/block/sda/device/ --\n", "", 1))
		put(t, root, "sys/fs/btrfs/d47a0000-0000-4000-8000-0000000000d1/devices/dm-0/dm/name", "data1\n")
		storages, disks := disksOf(t, root)
		if len(storages) != 2 || len(disks) != 2 {
			t.Errorf("%s: %d storages, %d disks", name, len(storages), len(disks))
			continue
		}
		if s := storages[0]; s.Name != "data" || s.Want != 2 || s.Have != 1 || s.Spare != 0 || s.Lost || !slices.Equal(s.Disks, []string{diskB}) {
			t.Errorf("%s: %+v", name, s)
		}
	}
}

// Linux names a Btrfs as somebody named it before, also by a link that can go.
func TestBtrfsNamedByALink(t *testing.T) {
	const link = "/dev/disk/by-id/ata-EXAMPLE"
	named := func() string {
		root := server(t, "btrfs-two-profiles", " - btrfs /dev/sda1 ", " - btrfs "+link+" ")
		put(t, root, "btrfs-devices", "1 "+link+"\n")
		put(t, root, "sys/fs/btrfs/d47a0000-0000-4000-8000-0000000000d1/devinfo/1/error_stats", "write_errs 3\n")
		return root
	}
	root := named()
	if err := errors.Join(os.MkdirAll(filepath.Join(root, "dev/disk/by-id"), 0o755), os.Symlink("../../sda1", filepath.Join(root, link))); err != nil {
		t.Fatal(err)
	}
	if s := dataOf(t, root); s.Name != "data" || len(s.Disks) != 2 || s.Faults[diskA] != 3 {
		t.Errorf("%+v", s)
	}
	// udev took the link away, and only the kernel knows what this is.
	root = named()
	put(t, root, "btrfs-ids", "/media/data d47a0000-0000-4000-8000-0000000000d1\n")
	if s := dataOf(t, root); s.Name != "data" || len(s.Disks) != 2 {
		t.Errorf("%+v", s)
	}
}

// One path that nobody can open must not hide all the disks.
func TestOneMountThatNobodyCanOpen(t *testing.T) {
	// The storage has three paths, and the shortest one does not open.
	s := dataOf(t, server(t, "md-btrfs", "\n/media/data ", "\n/other "))
	if s.Path != "/media/data" || s.Problem != Unreadable || s.Used != 0 || s.Spare != 1 || len(s.Disks) != 2 {
		t.Errorf("no path opens: %+v", s)
	}
	root := server(t, "one-ext4", "\n/media/films ", "\n/srv/films ")
	text, _ := os.ReadFile(filepath.Join(root, "proc/self/mountinfo"))
	put(t, root, "proc/self/mountinfo", string(text)+"31 22 8:1 / /srv/films rw,relatime shared:9 - ext4 /dev/sda1 rw\n")
	if s := dataOf(t, root); s.Problem != "" || s.Used == 0 {
		t.Errorf("another path opens: %+v", s)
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

// A disk that came a moment ago has no serial number yet. With only its model as a
// name, the panel would look for it for ever.
func TestEarlyDisk(t *testing.T) {
	const ready = `"serial": "EX9PX4", "wwn": "` + diskB + `"`
	early := func(files []string, change ...string) bool {
		root := server(t, "md-btrfs", change...)
		for _, f := range files {
			put(t, root, f, "x\n")
		}
		_, disks := disksOf(t, root)
		return disks[slices.IndexFunc(disks, func(d Disk) bool { return d.Device == "sdb" })].Early
	}
	udev := []string{"run/udev/data/b8:0", "run/udev/data/b179:0"}
	if !early(udev, ready, `"serial": null, "wwn": null`) {
		t.Error("udev did not read it yet")
	}
	if early(append(udev, "run/udev/data/b8:16"), ready, `"serial": null, "wwn": null`) {
		t.Error("udev read it, and it has no serial number")
	}
	if early(udev) {
		t.Error("it has its number")
	}
	if early(nil, ready, `"serial": null, "wwn": null`) {
		t.Error("a server without udev")
	}
}

// A memory card in a reader goes and comes, as a USB stick does. The built-in
// storage of a small server is the same kind of device, and it stays.
func TestMemoryCard(t *testing.T) {
	for _, c := range []struct {
		kind, want string
		outside    bool
	}{{"SD", "sd", true}, {"MMC", "card", false}, {"", "card", false}} {
		root := server(t, "plain")
		if c.kind != "" {
			put(t, root, "sys/block/mmcblk0/device/type", c.kind+"\n")
		}
		if _, disks := disksOf(t, root); disks[0].Kind != c.want || disks[0].Outside != c.outside {
			t.Errorf("%q: %+v", c.kind, disks[0])
		}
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

// Many people write a path with "/" at its end.
func TestFstabPath(t *testing.T) {
	const line = "/media/films ext4 defaults"
	for _, path := range []string{"/media/films/", "/media//films"} {
		if s := dataOf(t, server(t, "one-ext4", line, path+" ext4 defaults")); !s.Fixed {
			t.Errorf("%s: %+v", path, s)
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
