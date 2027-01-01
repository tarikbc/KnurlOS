package vm

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"
)

// These are on a home server, and the image of Debian does not have them.
var (
	raidPackages   = []string{"mdadm", "btrfs-progs", "liblzo2-2", "libreiserfscore0t64"}
	dockerPackages = []string{"docker.io", "containerd", "runc", "tini"}
	lockPackages   = []string{"cryptsetup-bin", "libcryptsetup12"}
)

const (
	atDisk = "/dev/disk/by-id/ata-QEMU_HARDDISK_"
	keeps  = 6 * time.Second // the helper gives the same answer for 5 seconds

	killHelper = "sudo pkill -KILL -f '^/usr/bin/knurlos helper'"
)

// truth asks the machine in another way and compares.
func (v *VM) truth() {
	v.t.Helper()
	if out, err := v.Run("sudo ./truth"); err != nil {
		v.t.Errorf("the panel and the server do not say the same: %v\n%s", err, out)
	}
}

// until waits for these findings, and for no other one.
func (v *VM) until(limit time.Duration, want string) (s status) {
	v.t.Helper()
	for end := time.Now().Add(limit); ; time.Sleep(time.Second) {
		s = v.status()
		if s.keys() == want {
			return s
		}
		if time.Now().After(end) {
			v.t.Fatalf("after %s it says %q and not %q\n%+v", limit, s.keys(), want, s)
		}
	}
}

// home makes the storage and the apps of a home server: two disks with md RAID 1
// and Btrfs, a fast disk, and Docker.
func home(t *testing.T) *VM {
	v := server(t, disk{"sata", 1 << 30, "TEST-A"}, disk{"sata", 1 << 30, "TEST-B"}, disk{"nvme", 512 << 20, "TEST-N"})
	v.Program("../truth", "truth")
	v.Program("./app", "app")
	v.Packages(slices.Concat(raidPackages, dockerPackages)...)
	v.must(`sudo sh -ec '
		echo update_initramfs=no >/etc/initramfs-tools/update-initramfs.conf # the system disk is not a RAID
		apt-get install -y mdadm btrfs-progs docker.io
		mdadm --create /dev/md0 --run --level=1 --raid-devices=2 --metadata=1.2 ` + atDisk + `TEST-A ` + atDisk + `TEST-B
		mdadm --detail --scan >>/etc/mdadm/mdadm.conf
		mkfs.btrfs -q -L data /dev/md0
		mkfs.ext4 -q -L fast /dev/disk/by-id/nvme-QEMU_NVMe_Ctrl_TEST-N
		mkdir -p /mnt/data /mnt/fast /srv/photos
		mount /dev/md0 /mnt/data
		btrfs subvolume create /mnt/data/photos
		umount /mnt/data
		echo "LABEL=data /mnt/data btrfs nofail 0 0
			LABEL=data /srv/photos btrfs nofail,subvol=photos 0 0
			LABEL=fast /mnt/fast ext4 nofail 0 0" >>/etc/fstab
		systemctl daemon-reload
		mount -a
		tar cf app.tar app
	' 2>&1`)
	v.docker("POST", "images/create?fromSrc=-&repo=example/app&tag=1", "@app.tar")
	v.app("photos", "", "unless-stopped", 8081)
	v.app("notes-web", "notes", "always", 8082)
	v.app("notes-db", "notes", "always", 0)
	v.must("sudo apt-get install -y ./knurlos.deb 2>&1")
	v.until(time.Minute, "")
	return v
}

// docker gives an order to Docker, as its own program does it. Debian has that
// program in a package of its own.
func (v *VM) docker(method, path, body string) {
	v.t.Helper()
	kind := "application/json"
	if strings.HasPrefix(body, "@") {
		kind = "application/x-tar"
	}
	v.must(fmt.Sprintf("sudo curl -sS --fail-with-body --unix-socket /run/docker.sock -X %s -H 'Content-Type: %s' --data-binary '%s' 'http://docker/%s'", method, kind, body, path))
}

// app makes a container from our small app and starts it. With a word it ends with
// a fault.
func (v *VM) app(name, project, restart string, port int, words ...string) {
	v.t.Helper()
	type m = map[string]any
	host := m{"RestartPolicy": m{"Name": restart}}
	if port > 0 {
		host["PortBindings"] = m{"80/tcp": []m{{"HostPort": fmt.Sprint(port)}}}
	}
	box := m{"Image": "example/app:1", "Entrypoint": []string{"/app"}, "Cmd": words, "ExposedPorts": m{"80/tcp": m{}}, "HostConfig": host}
	if project != "" {
		box["Labels"] = m{"com.docker.compose.project": project}
	}
	order, err := json.Marshal(box)
	if err != nil {
		v.t.Fatal(err)
	}
	v.docker("POST", "containers/create?name="+name, string(order))
	v.docker("POST", "containers/"+name+"/start", "")
}

func TestLookApps(t *testing.T) {
	t.Parallel()
	v := home(t)
	v.steps([]step{
		{"two apps run", func(t *testing.T) {
			f := v.look()
			if a := f.app(t, "photos"); a.State != "on" || a.Memory == 0 || !slices.Equal(a.Ports, []int{8081}) {
				t.Errorf("%+v", a)
			}
			if a := f.app(t, "notes"); a.State != "on" || len(a.Containers) != 2 || !slices.Equal(a.Ports, []int{8082}) || len(f.Apps.Values) != 2 {
				t.Errorf("%+v in %+v", a, f.Apps)
			}
			v.truth()
		}},
		{"an app that does not start", func(t *testing.T) {
			v.app("broken", "", "always", 0, "fault")
			v.until(30*time.Second, "app.failing app:broken")
			v.truth()
			if out := v.must(asPanel + "'/log?app=broken'"); !strings.Contains(out, `"Error: the database is not there"`) {
				t.Error(out)
			}
		}},
		{"a person stops an app", func(t *testing.T) {
			v.docker("POST", "containers/broken/stop", "")
			v.docker("POST", "containers/photos/stop", "")
			v.until(15*time.Second, "")
			f := v.look()
			if a, b := f.app(t, "broken"), f.app(t, "photos"); a.State != "off" || b.State != "off" || b.Memory != 0 {
				t.Errorf("%+v %+v", a, b)
			}
			v.truth()
			v.docker("DELETE", "containers/broken", "") // it starts again with Docker
		}},
		{"an app that ended with a fault", func(t *testing.T) {
			v.app("once", "", "no", 0, "fault")
			v.until(15*time.Second, "app.stopped app:once")
			v.truth()
			v.docker("DELETE", "containers/once", "")
			v.until(15*time.Second, "")
		}},
		{"Docker hangs", func(t *testing.T) {
			v.must("sudo pkill -STOP -x dockerd")
			time.Sleep(keeps)
			for range 2 {
				begin := time.Now()
				s := v.status()
				if d := time.Since(begin); d > 5*time.Second {
					t.Errorf("the answer needs %s", d)
				}
				if s.keys() != "unseen" || s.Findings[0].Values["what"] != "apps" { // so all others are good
					t.Errorf("%+v", s)
				}
			}
			v.must("sudo pkill -CONT -x dockerd")
			v.until(20*time.Second, "")
		}},
		{"a look does not start Docker", func(t *testing.T) {
			v.must("sudo systemctl stop docker.socket docker.service 2>&1")
			v.until(15*time.Second, "apps.off")
			v.truth()
			v.must("sudo systemctl start docker.socket") // the next word to it starts Docker
			for range 3 {
				time.Sleep(keeps)
				v.look()
			}
			if out, _ := v.Run("systemctl is-active docker.service"); out != "inactive\n" {
				t.Errorf("Docker is %q", out)
			}
			v.must("sudo systemctl start docker")
			v.until(30*time.Second, "")
			v.truth()
		}},
	})
}

func TestLookRaid(t *testing.T) {
	t.Parallel()
	v := home(t)
	const diskB = "disk:QEMU HARDDISK TEST-B"
	storage := "" // "storage:" and its ID
	raid := func(want string) {
		v.t.Helper()
		if now := v.must("cat /proc/mdstat"); !strings.Contains(now, want) {
			v.t.Errorf("the RAID is not %s, so this is not the test:\n%s", want, now)
		}
	}
	nameOf := func(serial string) string {
		return strings.TrimSpace(v.must("basename $(readlink -f " + atDisk + serial + ")"))
	}
	v.steps([]step{
		{"two disks hold the same files", func(t *testing.T) {
			f := v.look()
			if len(f.Storages.Values) != 3 || len(f.Disks.Values) != 5 { // with the two of the Debian image
				t.Fatalf("%+v %+v", f.Storages, f.Disks)
			}
			s := f.Storages.Values[0]
			storage = "storage:" + s.ID
			if s.Path != "/mnt/data" || s.Kind != "btrfs" || s.Spare != 1 || s.Want != 2 || s.Have != 2 || len(s.Disks) != 2 || !s.Fixed || s.ReadOnly {
				t.Errorf("%+v", s)
			}
			v.truth()
		}},
		{"a job that failed is not good after a power cut", func(t *testing.T) {
			v.must(`sudo sh -ec '
				unit() { printf "%b" "$2" >/etc/systemd/system/$1; }
				unit backup.service "[Service]\nType=oneshot\nExecStart=/usr/bin/test -e /srv/key\n"
				unit backup.timer "[Timer]\nOnCalendar=*-*-* 04:12:00\n[Install]\nWantedBy=timers.target\n"
				systemctl daemon-reload
				systemctl enable --now backup.timer
				systemctl start backup.service || true
				journalctl --sync
				sync'`)
			v.until(15*time.Second, "job.failed job:backup.service")
			v.truth()
			v.PowerCut()
			v.Start()
			v.until(time.Minute, "job.failed job:backup.service")
			if a := v.look().app(t, "notes"); a.State != "on" {
				t.Errorf("%+v", a)
			}
			v.truth()
			v.must("sudo touch /srv/key && sudo systemctl start backup.service")
			v.until(15*time.Second, "")
			v.truth()
		}},
		{"a disk is out, and nothing was written since then", func(t *testing.T) {
			v.must("sync && sudo mdadm --wait /dev/md0 || true")
			// Debian has a rule that tells the RAID about it. For a Btrfs there is none.
			v.must("sudo udevadm control --stop-exec-queue && echo 1 | sudo tee /sys/block/" + nameOf("TEST-B") + "/device/delete")
			s := v.until(15*time.Second, "disk.gone "+diskB)
			if f := s.Findings[0]; f.Values["serial"] != "TEST-B" || f.Values["form"] != "safe" {
				t.Errorf("%+v", f)
			}
			raid("[2/2]")
			v.truth()
		}},
		{"one cause gives one finding", func(t *testing.T) {
			v.must("sudo udevadm control --start-exec-queue && sudo touch /mnt/data/new && sudo sync")
			raid("[2/1]")
			time.Sleep(keeps)
			v.until(0, "disk.gone "+diskB)
			v.truth()
		}},
		{"the disk is back, and gets the files again", func(t *testing.T) {
			v.must(`for h in /sys/class/scsi_host/*/scan; do echo "- - -" | sudo tee $h; done; sudo udevadm settle`)
			v.until(15*time.Second, "raid.missing "+storage)
			v.truth()
			v.must("echo 500 | sudo tee /sys/block/md0/md/sync_speed_max && sudo mdadm /dev/md0 --remove detached --add " + atDisk + "TEST-B 2>&1")
			v.until(15*time.Second, "raid.copying "+storage)
			v.truth()
			v.must("echo 1000000 | sudo tee /sys/block/md0/md/sync_speed_max")
			v.until(time.Minute, "")
			v.truth()
		}},
		{"only to read, and full", func(t *testing.T) {
			v.must("sudo mount -o remount,ro /mnt/data")
			v.until(15*time.Second, "storage.readonly "+storage)
			v.truth()
			v.must("sudo mount -o remount,rw /mnt/data")
			for _, full := range []struct {
				part  int
				light string
			}{{88, "warn"}, {96, "bad"}} {
				v.until(time.Minute, "")
				v.must(fmt.Sprintf(`set -- $(df -B1 --output=used,avail /mnt/data | tail -1); sudo fallocate -l $((($1 + $2) * %d / 100 - $1)) /mnt/data/films && sudo sync`, full.part))
				if f := v.until(15*time.Second, "storage.full "+storage).Findings[0]; f.Light != full.light {
					t.Errorf("%d %% full: %+v", full.part, f)
				}
				v.truth()
				v.must("sudo rm /mnt/data/films && sudo sync")
			}
			v.until(time.Minute, "")
		}},
		{"a disk hangs, and the helper was killed", func(t *testing.T) {
			// Linux gives up after 30 seconds. A disk that dies can hold it for longer.
			v.must("echo 170 | sudo tee /sys/block/" + nameOf("TEST-B") + "/device/timeout")
			v.Hang("TEST-B", true)
			v.must("sudo systemd-run -q --unit stuck sh -c 'head -c 8M /dev/urandom >/mnt/data/stuck; sync' && sleep 1 && " + killHelper)
			looks := 0
			for begin := time.Now(); ; looks++ {
				asked := time.Now()
				s := v.status()
				if d := time.Since(asked); d > 5*time.Second {
					t.Errorf("the answer needs %s", d)
				}
				if s.keys() == "unseen" && strings.HasPrefix(s.Findings[0].Values["what"], "health:Disk ") { // so all others are good
					break
				}
				if s.keys() != "looking" || time.Since(begin) > 20*time.Second {
					t.Fatalf("after %s: %+v", time.Since(begin), s)
				}
			}
			if hangs := v.must("ps -eo state,args | grep '[s]martctl'"); looks == 0 || strings.Count(hangs, "\n") != 1 || !strings.HasPrefix(hangs, "D ") {
				t.Errorf("after %d looks, these ask the disks:\n%s", looks, hangs)
			}
			v.Hang("TEST-B", false)
			v.must(killHelper)
			v.until(20*time.Second, "")
			v.truth()
		}},
	})
}

// TestLookLocked has two disks with LUKS, and a Btrfs over both.
func TestLookLocked(t *testing.T) {
	t.Parallel()
	v := server(t, disk{"sata", 1 << 30, "TEST-A"}, disk{"sata", 1 << 30, "TEST-B"}, disk{"sata", 1 << 30, "TEST-C"}, disk{"sata", 1 << 30, "TEST-D"})
	v.Program("../truth", "truth")
	v.Packages(slices.Concat(raidPackages, lockPackages)...)
	const open = `for d in A B; do echo -n secret | cryptsetup open --key-file=- ` + atDisk + `TEST-$d data-$d; done; mount /mnt/data`
	v.must(`sudo sh -ec '
		apt-get install -y btrfs-progs cryptsetup-bin
		for d in A B; do echo -n secret | cryptsetup luksFormat -q --pbkdf=pbkdf2 --pbkdf-force-iterations=1000 ` + atDisk + `TEST-$d -; done
		mkdir /mnt/data
		echo "/dev/mapper/data-A /mnt/data btrfs noauto,nofail 0 0" >>/etc/fstab
		for d in A B; do echo -n secret | cryptsetup open --key-file=- ` + atDisk + `TEST-$d data-$d; done
		mkfs.btrfs -q -L data -d raid1 -m raid1 /dev/mapper/data-A /dev/mapper/data-B
		mount /mnt/data' 2>&1`)
	v.must("sudo apt-get install -y ./knurlos.deb 2>&1")
	good := func(t *testing.T) {
		v.until(30*time.Second, "")
		if s := v.look().Storages.Values[0]; s.Path != "/mnt/data" || s.Spare != 1 || s.Want != 2 || s.Have != 2 || len(s.Disks) != 2 {
			t.Errorf("%+v", s)
		}
		v.truth()
	}
	v.steps([]step{
		{"open, both disks hold the same files", good},
		{"closed, nothing is gone", func(t *testing.T) {
			v.must("sudo sh -ec 'umount /mnt/data; cryptsetup close data-A; cryptsetup close data-B'")
			v.until(15*time.Second, "storage.locked")
			v.truth()
		}},
		{"the server starts with closed disks", func(t *testing.T) {
			v.PowerCut()
			v.Start()
			v.until(time.Minute, "storage.locked")
			v.truth()
		}},
		{"open again", func(t *testing.T) {
			v.must("sudo sh -ec '" + open + "'")
			good(t)
		}},
		{"a disk is out, and nobody tells the Btrfs", func(t *testing.T) {
			v.must("echo 1 | sudo tee /sys/block/$(basename $(readlink -f " + atDisk + "TEST-B))/device/delete")
			f := v.until(15*time.Second, "disk.gone disk:QEMU HARDDISK TEST-B").Findings[0]
			if f.Values["form"] != "safe" {
				t.Errorf("%+v", f)
			}
			v.truth()
		}},
		// Linux names a Btrfs by one of its disks. Debian closes it if this one goes.
		{"the disk that gives the name is out", func(t *testing.T) {
			v.must(`sudo sh -ec '
				mkdir /mnt/films
				mkfs.btrfs -q -L films -d raid1 -m raid1 ` + atDisk + `TEST-C ` + atDisk + `TEST-D
				echo "LABEL=films /mnt/films btrfs nofail 0 0" >>/etc/fstab
				udevadm settle
				systemctl daemon-reload
				mount /mnt/films'`)
			time.Sleep(keeps)
			const b = "disk.gone disk:QEMU HARDDISK TEST-B"
			v.until(0, b)
			if s := v.look().Storages.Values; len(s) != 3 || s[1].Path != "/mnt/films" || s[1].Spare != 1 || len(s[1].Disks) != 2 {
				t.Fatalf("%+v", s)
			}
			v.truth()
			name := strings.TrimSpace(v.must("readlink -f $(findmnt -no SOURCE /mnt/films)"))
			out := strings.TrimSpace(v.must("lsblk -dno SERIAL " + name))
			other := map[string]string{"TEST-C": "TEST-D", "TEST-D": "TEST-C"}[out]
			films := "storage:" + strings.TrimSpace(v.must("findmnt -no UUID /mnt/films"))
			v.must("echo 1 | sudo tee /sys/block/" + strings.TrimPrefix(name, "/dev/") + "/device/delete")
			both := b + ", disk.gone disk:QEMU HARDDISK " + out
			v.until(15*time.Second, both+", storage.gone "+films)
			v.truth()
			v.must("sudo mount -o degraded " + atDisk + other + " /mnt/films")
			s := v.until(15*time.Second, both)
			if f := s.Findings[1]; f.Values["form"] != "safe" {
				t.Errorf("%+v", f)
			}
			v.truth()
		}},
	})
}
