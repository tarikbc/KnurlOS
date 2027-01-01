package unlock

import (
	"encoding/json"
	"fmt"
	"github.com/tarikbc/KnurlOS/internal/look"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const fsID = "11111111-2222-3333-4444-555555555555"

func id(i int) string { return fmt.Sprintf("12345678-1111-2222-3333-%012d", i) }
func put(t *testing.T, root, key, text string) {
	t.Helper()
	name := filepath.Join(root, key)
	if err := os.MkdirAll(filepath.Dir(name), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(name, []byte(text), 0600); err != nil {
		t.Fatal(err)
	}
}
func layout(t *testing.T, n int) (root, blocks, config string) {
	t.Helper()
	root = t.TempDir()
	put(t, root, "proc/sys/kernel/random/boot_id", id(90))
	put(t, root, "proc/stat", "btime 1700000000\n")
	put(t, root, "proc/self/mountinfo", "21 11 8:0 / / rw - ext4 /dev/sda rw\n")
	put(t, root, "statfs", "/ 1000 500 400 4096\n")
	put(t, root, "sys/block/sda/device/x", "")
	var members, drives []string
	drives = append(drives, `{"name":"sda","kname":"sda","serial":"BOOT","type":"disk","size":4096,"maj:min":"8:0","uuid":"root","fstype":"ext4"}`)
	for i := 1; i <= n; i++ {
		name := fmt.Sprintf("sd%c", 'a'+i)
		put(t, root, "sys/block/"+name+"/device/x", "")
		members = append(members, fmt.Sprintf(`{"number":%d,"uuid":"%s","serial":"TEST-%d"}`, i, id(i), i))
		drives = append(drives, fmt.Sprintf(`{"name":%q,"kname":%q,"serial":"TEST-%d","type":"disk","size":8192,"maj:min":"8:%d","uuid":"%s","fstype":"crypto_LUKS"}`, name, name, i, i*16, id(i)))
	}
	blocks = `{"blockdevices":[` + strings.Join(drives, ",") + `]}`
	config = `{"filesystem":"` + fsID + `","members":[` + strings.Join(members, ",") + `],"units":["photos.service"]}`
	put(t, root, "lsblk", blocks)
	put(t, root, "etc/knurlos/disks.json", config)
	return
}
func TestDiscover(t *testing.T) {
	for _, n := range []int{1, 2, 4} {
		root, blocks, _ := layout(t, n)
		p, err := Discover(t.Context(), root)
		if err != nil || p.State != "closed" || p.Revision == "" || len(p.Members) != n || p.Members[0].Number != 1 {
			t.Fatal(p, err)
		}
		data, _ := json.Marshal(p)
		for _, private := range []string{fsID, id(1), "sdb", "/dev/", "TEST-1", "knurl-1"} {
			if strings.Contains(string(data), private) {
				t.Fatal("private field", private, string(data))
			}
		}
		put(t, root, "lsblk", strings.ReplaceAll(blocks, "sdb", "sdz"))
		put(t, root, "sys/block/sdz/device/x", "")
		newer, err := Discover(t.Context(), root)
		if err != nil || newer.Members[0].Number != 1 || newer.Revision == p.Revision {
			t.Fatal(newer, err)
		}
	}
	for _, bad := range []string{"serial", "duplicate", "system", "target", "symlink", "writable", "wrong UUID", "duplicate config", "unknown filesystem"} {
		t.Run(bad, func(t *testing.T) {
			root, b, c := layout(t, 2)
			name := filepath.Join(root, "etc/knurlos/disks.json")
			switch bad {
			case "serial":
				put(t, root, "lsblk", strings.Replace(b, "TEST-1", "NEW", 1))
			case "duplicate":
				put(t, root, "lsblk", strings.Replace(b, id(2), id(1), 1))
			case "system":
				put(t, root, "proc/self/mountinfo", "21 11 8:16 / / rw - ext4 /dev/sdb rw\n")
			case "target":
				put(t, root, "etc/knurlos/disks.json", strings.Replace(c, "photos.service", "../bad.target", 1))
			case "symlink":
				if os.Rename(name, name+".old") != nil || os.Symlink(name+".old", name) != nil {
					t.Fatal("link")
				}
			case "writable":
				if os.Chmod(name, 0666) != nil {
					t.Fatal("chmod")
				}
			case "wrong UUID":
				put(t, root, "lsblk", strings.Replace(b, id(1), id(6), 1))
			case "duplicate config":
				put(t, root, "etc/knurlos/disks.json", strings.Replace(c, id(1), id(2), 1))
			case "unknown filesystem":
				put(t, root, "etc/knurlos/disks.json", strings.Replace(c, fsID, "not-an-id", 1))
			}
			if _, err := Discover(t.Context(), root); err == nil {
				t.Fatal("unsafe configuration accepted")
			}
		})
	}
}

func TestMountMembership(t *testing.T) {
	root, _, _ := layout(t, 1)
	p, err := Discover(t.Context(), root)
	if err != nil {
		t.Fatal(err)
	}
	v := p.Members[0].Volume
	v.Mapper, v.Filesystem, v.Kind = "knurl-1", fsID, "btrfs"
	v.MappedNumber = "253:0"
	put(t, root, "sys/fs/btrfs/"+fsID+"/devices/dm-0/dev", "253:0")
	store := look.Storage{Path: MountPoint, ID: fsID, Kind: "btrfs", Have: 1, Want: 1, Disks: []string{v.DiskID}, Counted: true}
	if _, err := inspect(root, p.Config, p.Boot, []look.Volume{v}, []look.Storage{store}); err != nil {
		t.Fatal("rejected exact match", err)
	}
	for _, bad := range []string{"device number", "missing", "extra", "unknown", "lost", "other", "same UUID"} {
		s := store
		volumes := []look.Volume{v}
		switch bad {
		case "device number":
			volumes[0].MappedNumber = "253:9"
		case "missing":
			s.Want = 2
		case "extra":
			s.Disks = []string{"TEST-1", "EXTRA"}
		case "unknown":
			s.Counted = false
		case "lost":
			s.Lost = true
		case "other":
			s.Disks = []string{"EXTRA"}
		case "same UUID":
			volumes = append(volumes, look.Volume{Serial: "OTHER", UUID: id(8), Mapper: "another", Filesystem: fsID})
		}
		if _, err := inspect(root, p.Config, p.Boot, volumes, []look.Storage{s}); err == nil {
			t.Error("accepted", bad)
		}
	}
}
