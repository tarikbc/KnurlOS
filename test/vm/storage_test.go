package vm

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestStorageUnknown(t *testing.T) {
	s := storageGuest(t, 5)
	// An unrecognized signature, conflicting ext4 and Btrfs superblocks,
	// ZFS uberblock markers, a locked volume and a missing probe result.
	s.pipe(diskKey, `
printf "unsupported existing data" | dd of=/dev/disk/by-id/ata-QEMU_HARDDISK_GUEST0001 conv=notrunc status=none
mkfs.ext4 -q /dev/disk/by-id/ata-QEMU_HARDDISK_GUEST0002
mkfs.btrfs -q /dev/disk/by-id/ata-QEMU_HARDDISK_GUEST0003
dd if=/dev/disk/by-id/ata-QEMU_HARDDISK_GUEST0003 of=/dev/disk/by-id/ata-QEMU_HARDDISK_GUEST0002 bs=4K count=1 skip=16 seek=16 conv=notrunc status=none
wipefs -a /dev/disk/by-id/ata-QEMU_HARDDISK_GUEST0003
python3 - <<'PY'
import struct
with open('/dev/disk/by-id/ata-QEMU_HARDDISK_GUEST0003','r+b') as f:
    for n in range(128):
        f.seek(131072+n*1024)
        f.write(struct.pack('<QQ',0xbab10c,5000))
PY
cryptsetup luksFormat -q --type luks2 --pbkdf=pbkdf2 --pbkdf-force-iterations=1000 /dev/disk/by-id/ata-QEMU_HARDDISK_GUEST0004 -
udevadm trigger --action=change --subsystem-match=block; udevadm settle; sync
lsblk -o KNAME,SERIAL,FSTYPE,RO`)
	for i := 1; i <= 5; i++ {
		s.caseOf(fmt.Sprint(i), func(t *testing.T) {
			if i == 5 {
				// The fifth disk really is empty. A failed probe must still
				// prevent the panel from claiming it is a blank candidate.
				s.shell(`mkdir -p /run/systemd/system/knurlos-storage.service.d
printf '[Service]\nBindReadOnlyPaths=/usr/bin/false:/usr/sbin/wipefs\n' >/run/systemd/system/knurlos-storage.service.d/probe.conf
systemctl stop knurlos-storage.service; systemctl daemon-reload`)
			}
			before := s.writes(device(i))
			defer s.noWrites(before, device(i))
			inv := s.scan()
			d := s.member(inv, i)
			if d.State == "blank" || d.State == "" || i == 4 && d.State != "encrypted" {
				t.Fatalf("wrong state %+v", d)
			}
			req := fields{"revision": inv.Revision, "ids": []string{d.ID}}
			var answer struct{ Format, Error string }
			s.api(s.owner, "/preview", req, &answer, 400, 403, 409)
			if answer.Format == "blank" || answer.Error == "" || i == 5 && answer.Error != "unrecognized" {
				t.Fatalf("invalid preview %+v", answer)
			}
			if got := s.member(s.scan(), i); got.State == "blank" || strings.Contains(got.Reason, "empty") {
				t.Fatalf("unexpected empty disk %+v", got)
			}
		})
	}
}

func TestStorageBootDisk(t *testing.T) {
	s := storageGuest(t, 1)
	// An inactive boot entry still protects its disk. The alias points to an
	// ordinary Linux filesystem that would otherwise look like user data.
	s.shell("mkfs.ext4 -q " + device(1) + "; echo '" + device(1) + " /boot/standby ext4 noauto,nofail 0 0' >>/etc/fstab; udevadm settle")
	// Grow only the VM's disposable overlay. Disable cloud-init growth before
	// the next boot. Debian appends partitions without moving the root.
	s.shell(`touch /etc/growroot-disabled
printf 'growpart:\n  mode: off\nresize_rootfs: false\n' >/etc/cloud/cloud.cfg.d/99-static-root.cfg
sync`)
	s.PowerCut()
	s.bootSerial = "VMBOOT"
	s.tool("qemu-img", "resize", "-q", s.file("disk.qcow2"), "+3G")
	s.Start()
	s.shell(`test "$(findmnt -no SOURCE /)" = /dev/vda1
sfdisk --no-reread --no-tell-kernel --relocate gpt-bak-std /dev/vda
printf ',64M,S\n,128M,L\n,2G,L\n' | sfdisk --append --no-reread --no-tell-kernel /dev/vda
partx -a -n 2:4 /dev/vda
udevadm settle
mkswap /dev/vda2
swapon /dev/vda2
mkfs.ext4 -q /dev/vda3
mount -o ro,noload /dev/vda3 /mnt/fixture
udevadm trigger --action=change --subsystem-match=block; udevadm settle; sync`)
	preserved := `sfdisk --dump /dev/vda; find /boot -type f -exec sha256sum {} + | sort; sha256sum /etc/fstab /dev/vda2 /dev/vda3; head -c 4194304 ` + device(1) + ` | sha256sum`
	before := s.shell(preserved)
	inv := s.scan()
	standby := s.member(inv, 1)
	if standby.State != "excluded" || standby.Reason != "system" {
		t.Fatalf("inactive boot alias was selectable %+v", standby)
	}
	s.api(s.owner, "/preview", fields{"ids": []string{standby.ID}, "revision": inv.Revision}, nil, 400, 409)
	var free storageDisk
	var excluded int
	for _, d := range inv.Disks {
		if !strings.HasSuffix(d.Label, "BOOT") {
			continue
		}
		if d.Partition == 4 {
			free = d
			continue
		}
		if d.State != "excluded" && d.State != "busy" {
			t.Fatalf("system disk offered %+v", d)
		}
		s.api(s.owner, "/plan", fields{"action": "create", "revision": inv.Revision, "ids": []string{d.ID}, "copies": 1}, nil, 400, 409, 422)
		excluded++
	}
	if excluded < 5 || free.ID == "" || free.Size != 2<<30 {
		t.Fatalf("unverified system partition %+v", inv.Disks)
	}
	var p folders
	s.api(s.owner, "/preview", fields{"revision": inv.Revision, "ids": []string{free.ID}}, &p, 200)
	if p.Format != "blank" {
		t.Fatalf("cannot inspect free partition %+v", p)
	}
	body, _ := s.ready(fields{"action": "create", "revision": s.scan().Revision, "ids": []string{free.ID}, "copies": 1})
	s.finish(body)
	s.profiles(1, 1)
	s.shell("cryptsetup isLuks /dev/vda4")
	want := s.writeSample()
	if s.shell(preserved) != before {
		t.Fatal("system partition changed")
	}
	s.PowerCut()
	s.Start()
	s.owner.wantPerson("alex")
	s.openAs("passphrase", diskKey)
	s.checkSample(want)
	if s.shell(preserved) != before {
		t.Fatal("partition table or original data changed at restart")
	}
}

func TestStoragePreview(t *testing.T) {
	for _, kind := range []string{"ext4", "xfs", "btrfs", "md", "luks"} {
		t.Run(kind, func(t *testing.T) {
			s := storageGuest(t, 2)
			v := s.existing(kind, "")
			const resources = `findmnt -rn -t ext4,xfs,btrfs -o SOURCE,TARGET | sort
ls /dev/mapper | sort
cat /proc/mdstat`
			before := s.hash(v.devices...)
			host := s.shell(resources)
			var p folders
			func() {
				if kind == "md" {
					defer s.diagnoseMirror()
				}
				defer s.unchanged(before, v.devices...)
				if kind == "xfs" {
					t.Log("before preview", s.probeFacts(device(1)))
					defer func() { t.Log("after preview", s.probeFacts(device(1))) }()
				}
				p = s.preview(v.secret, v.numbers...)
			}()
			if p.Format != v.format || !slices.ContainsFunc(p.Folders, func(f struct{ ID, Name string }) bool { return f.Name == "Photos" && f.ID != "" }) {
				t.Fatalf("folder missing %+v", p)
			}
			if host != s.shell(resources) {
				t.Fatal("preview leaked a mount, array or mapping")
			}
			if kind == "md" {
				s.shell("echo 1 >/sys/class/block/$(basename $(readlink -f " + device(2) + "))/device/delete; udevadm settle")
			} else if kind == "luks" {
				s.api(s.owner, "/preview", fields{"ids": []string{s.member(s.scan(), 1).ID}, "revision": s.scan().Revision, "secret": "invalid fixture key"}, nil, 403, 409)
			} else {
				s.dirty(kind)
				before = s.hash(device(1))
			}
			req := s.request("preview", 1)
			delete(req, "action")
			var reject struct{ Error string }
			s.api(s.owner, "/preview", req, &reject, 400, 403, 409, 422)
			if kind != "luks" && kind != "md" && reject.Error != "dirty" {
				t.Fatalf("wrong dirty volume result %q", reject.Error)
			}
			if reject.Error == "" {
				t.Fatal("no explanation for missing member or dirty journal")
			}
			if kind == "md" {
				before = strings.Split(before, "\n")[0] + "\n"
			}
			s.unchanged(before, device(1))
		})
	}
}

func TestStorageKeep(t *testing.T) {
	t.Run("acl", keepACL)
	for _, kind := range []string{"ext4", "xfs", "btrfs", "md", "luks"} {
		t.Run(kind, func(t *testing.T) {
			s := storageGuest(t, 2)
			v := s.existing(kind, "")
			const manual = `sha256sum /etc/fstab /etc/mdadm/mdadm.conf; find /etc/systemd/system -type f -exec sha256sum {} + | sort`
			state := s.shell(manual)
			reviewed := s.preview(v.secret, v.numbers...)
			p := s.plan(s.request("keep", v.numbers...))
			if len(p.Intent.Folders) != 0 {
				t.Fatal("implicit sharing")
			}
			body := s.authorize(p)
			if v.secret != "" {
				body["secret"] = v.secret
			}
			r := s.finish(body)
			s.shell("systemctl restart knurlos-panel; sync")
			if again := s.receipt(r.ID); again.Phase != "complete" {
				t.Fatal(again)
			}
			s.PowerCut()
			s.Start()
			if again := s.receipt(r.ID); again.Phase != "complete" {
				t.Fatal(again)
			}
			if s.shell(manual) != state {
				t.Fatal("Debian or service configuration changed")
			}
			if kind == "ext4" {
				counts := s.writes(v.devices...)
				again := s.preview(v.secret, v.numbers...)
				if !slices.Contains(again.Features, "kept") || slices.Contains(again.Features, "keep") || slices.Contains(again.Warnings, "collision") || !slices.Equal(again.Folders, reviewed.Folders) {
					t.Fatalf("preview lost ownership of the new knurlos folder after reboot: %+v", again)
				}
				s.noWrites(counts, v.devices...)
			}
			s.checkLegacy(v, true)
		})
	}
}

func TestStorageHostileFiles(t *testing.T) {
	s := storageGuest(t, 1)
	v := s.existing("ext4", `mkdir '<img onerror=alert(1)>' $'line\nbreak'
mkfifo special
ln -s /etc outside
ln -s /root knurlos
printf '#!/bin/sh\ntouch /run/unwanted\n' >runme
chmod +x runme`)
	before := s.hash(v.devices...)
	defer s.unchanged(before, v.devices...)
	p := s.preview("", 1)
	if !slices.Contains(p.Warnings, "collision") {
		t.Fatalf("unsafe name not detected %+v", p)
	}
	var literal bool
	for _, f := range p.Folders {
		if strings.ContainsAny(f.Name, "\n\r") || slices.Contains([]string{"outside", "knurlos", "special", "runme"}, f.Name) {
			t.Fatal("unsafe preview", f)
		}
		literal = literal || f.Name == "<img onerror=alert(1)>"
	}
	if !literal {
		t.Fatal("HTML name did not survive as text")
	}
	approval := s.authorize(s.plan(s.request("keep", 1)))
	s.wait(s.submit(approval), "failed")
	s.shell("test ! -e /run/unwanted; test ! -e /root/knurlos")
}

func TestStorageLayout(t *testing.T) {
	for n := 1; n <= 4; n++ {
		for copies := 1; copies <= min(3, n); copies++ {
			t.Run(fmt.Sprintf("%d_disks_%d_copies", n, copies), func(t *testing.T) {
				s := storageGuest(t, n)
				s.inspectBlank(rangeOf(n)...)
				req := s.request("create", rangeOf(n)...)
				req["copies"] = min(n+1, 4)
				s.api(s.owner, "/plan", req, nil, 400, 409)
				key := s.create(n, copies)
				for i := 1; i <= n; i++ {
					if !s.keyWorks(diskKey, i) || !s.keyWorks(key, i) {
						t.Fatalf("access missing on member %d", i)
					}
				}
				s.shell("mapped=" + s.mapping(1) + "\n" + `for d in /dev/disk/by-id/ata-QEMU_HARDDISK_GUEST*;do
cryptsetup luksDump "$d" | grep -Eq 'sector: +4096'
done
btrfs inspect-internal dump-super "$mapped" | grep -qi BLOCK_GROUP_TREE
btrfs inspect-internal dump-super "$mapped" | grep -qi crc32c
for folder in apps files system; do btrfs subvolume show /srv/knurl/$folder; done`)
			})
		}
	}
}

func TestStorageCapacity(t *testing.T) {
	s := storageGuest(t, 3, 2<<30, 4<<30, 2<<30)
	s.shell("printf 'label: gpt\\n,512M,L\\n,512M,L\\n' | sfdisk " + device(3) + "; udevadm settle")
	inv := s.scan()
	var ids []string
	for _, d := range inv.Disks {
		if strings.HasSuffix(d.Label, "0003") && d.Partition != 0 {
			s.api(s.owner, "/preview", fields{"ids": []string{d.ID}, "revision": s.scan().Revision}, nil, 200)
			ids = append(ids, d.ID)
		}
	}
	if len(ids) != 2 {
		t.Fatalf("wrong partition count %d", len(ids))
	}
	s.api(s.owner, "/plan", fields{"action": "create", "ids": ids, "revision": s.scan().Revision, "copies": 2}, nil, 400, 409)
	s.create(2, 2)
	measure := func() uint64 {
		t.Helper()
		space := s.scan().Summary.Free
		var actual uint64
		fmt.Sscan(s.shell("cd /srv/knurl; sync -f .; python3 -c 'import os; st=os.statvfs(\".\"); print(st.f_bavail*st.f_frsize)'"), &actual)
		t.Logf("free bytes: panel %d, Debian %d", space, actual)
		if space == 0 || space > actual+1<<20 || actual > space+1<<20 {
			t.Fatal("incorrect usable space")
		}
		return space
	}
	before := measure()
	s.shell("dd if=/dev/urandom of=/srv/knurl/known bs=1M count=64 conv=fsync status=none; sync -f /srv/knurl")
	if after := measure(); after >= before || before-after < 60<<20 {
		t.Fatal("known write did not consume its space")
	}
}

func TestStorageConsent(t *testing.T) {
	s := storageGuest(t, 2)
	s.shell("mkfs.ext4 -q " + device(2) + "; mount " + device(2) + " /mnt/fixture; cd /mnt/fixture\n" + seed + "cd /; umount /mnt/fixture; udevadm trigger --action=change --subsystem-match=block; udevadm settle")
	before := s.writes(device(1), device(2))
	defer s.noWrites(before, device(1), device(2))
	// A direct client has disk IDs, but never reviewed the existing files.
	data := s.member(s.scan(), 2)
	if data.Format != "ext4" || data.State != "kept" {
		t.Fatalf("wrong ext4 fixture %+v", data)
	}
	direct := s.request("create", 2)
	direct["copies"] = 1
	var denied struct{ Error string }
	s.api(s.owner, "/plan", direct, &denied, 409)
	if denied.Error != "preview_required" {
		t.Fatalf("wrong unreviewed create refusal %q", denied.Error)
	}
	s.noWrites(before, device(1), device(2))
	// No family management UI exists yet. Seed a synthetic family login from
	// the guest's own fixture account, retaining the real authentication path.
	s.shell(`runuser -u knurlos -- python3 - <<'PY'
import sqlite3
with sqlite3.connect('/var/lib/knurlos/panel.db') as db:
 db.execute("INSERT INTO person(name,name_key,role,password,created) SELECT 'pat','pat','family',password,created FROM person WHERE role='owner'")
PY`)
	family := s.browser(t, 443)
	family.want("POST", "/api/signin", map[string]string{"name": "pat", "password": password}, 200, "family")
	s.api(family, "", nil, nil, 403)
	s.api(family, "/plan", fields{}, nil, 403)
	s.inspectBlank(1)
	req := s.request("create", 1)
	req["copies"] = 1
	p := s.plan(req)
	s.api(s.owner, "/authorize", fields{"id": p.ID, "password": password}, nil, 409)
	s.paper(p)
	s.api(s.owner, "/paper", fields{"id": p.ID}, nil, 409)
	body := s.authorize(p)
	body["secret"] = diskKey
	s.api(s.owner, "/confirm", body, nil, 400)
	s.api(s.owner, "/cancel", fields{"id": p.ID}, nil, 204)
	body["slide"] = true
	s.api(s.owner, "/confirm", body, nil, 409)
	body, _ = s.ready(req)
	other := s.browser(t, 443)
	other.want("POST", "/api/signin", map[string]string{"name": "alex", "password": password}, 200, "alex")
	s.api(other, "/confirm", body, nil, 409)
	s.shell("date -s '+16 minutes'")
	s.api(s.owner, "/confirm", body, nil, 409)
	next := s.plan(req)
	s.paper(next)
	s.api(s.owner, "/authorize", fields{"id": next.ID}, nil, 403)
	body = s.authorize(next)
	body["slide"] = true
	body["secret"] = diskKey
	reset := find(t, resetCode, s.must("sudo knurlos code"))
	other.want("POST", "/api/reset", map[string]string{"code": reset, "password": "new test password"}, 200, "alex")
	s.api(s.owner, "/confirm", body, nil, 401)
}

func TestStorageKeys(t *testing.T) {
	s := storageGuest(t, 2)
	paper := s.create(2, 2)
	want := s.writeSample()
	s.PowerCut()
	s.Start()
	u := &lab{VM: s.VM, phone: s.owner}
	p := u.waitOpen("closed")
	for i := range 8 {
		mistake := []byte(paper)
		at := i*6 + 5
		mistake[at] = '0' + (mistake[at]-'0'+1)%10
		s.owner.want("POST", "/api/unlock", map[string]string{"kind": "recovery", "revision": p.Revision, "secret": string(mistake)}, 400, fmt.Sprintf(`"group":%d`, i+1))
	}
	for _, k := range []struct{ kind, secret string }{{"passphrase", diskKey}, {"recovery", paper}} {
		for i := 1; i <= 2; i++ {
			if !s.keyWorks(k.secret, i) {
				t.Fatalf("%s failed on %s", k.kind, serial(i))
			}
		}
		s.openAs(k.kind, k.secret)
		s.checkSample(want)
		if k.kind == "passphrase" {
			s.PowerCut()
			s.Start()
		}
	}
	// A successful change must retire the previous key on *every* member.
	rotate, _ := s.ready(s.request("passphrase", 1, 2))
	const replacement = "later fixture access"
	rotate["next"] = replacement
	s.finish(rotate)
	restore, nextPaper := s.ready(s.request("recovery", 1, 2))
	restore["secret"] = replacement
	s.finish(restore)
	for i := 1; i <= 2; i++ {
		if !s.keyWorks(replacement, i) || !s.keyWorks(nextPaper, i) || s.keyWorks(diskKey, i) || s.keyWorks(paper, i) {
			t.Fatalf("rotation did not complete on member %d", i)
		}
	}
	s.PowerCut()
	s.Start()
	s.openAs("recovery", nextPaper)
	s.checkSample(want)
}

// Collect process, cgroup and OOM evidence without logging any argument or
// environment value. The monitor exits with its SSH pipe or the stop marker.
func (s *storageLab) monitor(unit string) func(...string) {
	s.t.Helper()
	const observe = `import time, pathlib, sys, json
P=pathlib.Path
group=P('/sys/fs/cgroup/knurlos.slice')/(sys.argv[1]+'.service')
stop=P('/run/storage-meter-stop')
peak=running=oom=0
fields=set()
print('ready')
while not stop.exists():
    try:
        peak=max(peak,int((group/'memory.peak').read_text()))
        for line in (group/'memory.events').read_text().splitlines():
            if line.startswith('oom_kill '): oom=max(oom,int(line.split()[1]))
    except OSError: pass
    count=0
    for p in P('/proc').glob('[0-9]*'):
        try:
            name=(p/'comm').read_text().strip()
            if name=='cryptsetup': count+=1
            if name not in ('cryptsetup','knurlos','sh','bash','btrfs','mkfs.btrfs'): continue
            for source in ['cmdline','environ']:
                fields.add((p/source).read_bytes())
        except OSError: pass
    running=max(running,count)
    time.sleep(.04)
keys=json.load(sys.stdin) or []
leaked = any(k.encode() in f for k in keys for f in fields)
print(json.dumps([peak,running,oom,int(leaked)]))`
	cmd := s.ssh("sudo python3 -u -c '" + strings.ReplaceAll(observe, "'", `'\''`) + "' " + unit)
	input, err := cmd.StdinPipe()
	if err != nil {
		s.t.Fatal(err)
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		s.t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		s.t.Fatal(err)
	}
	s.t.Cleanup(func() {
		if cmd.ProcessState == nil {
			input.Close()
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
		}
	})
	r := bufio.NewReader(out)
	if ready, _ := r.ReadString('\n'); ready != "ready\n" {
		s.t.Fatal("process monitor failed")
	}
	from := time.Now()
	return func(keys ...string) {
		s.t.Helper()
		if err := json.NewEncoder(input).Encode(keys); err != nil {
			s.t.Fatal(err)
		}
		input.Close()
		s.shell("touch /run/storage-meter-stop")
		line, err := r.ReadString('\n')
		var samples [4]int
		if err != nil || json.Unmarshal([]byte(line), &samples) != nil {
			s.t.Fatal("no process samples")
		}
		if cmd.Wait() != nil {
			s.t.Fatal("incomplete process log")
		}
		s.t.Logf("%s took %s, peak bytes %d, parallel tools %d, OOM kills %d", unit, time.Since(from), samples[0], samples[1], samples[2])
		if samples[0] <= 0 || samples[0] > 640<<20 || samples[1] != 1 || samples[2] != 0 {
			s.t.Fatal("key service limits")
		}
		if samples[3] != 0 {
			s.t.Fatal("secret in arguments or environment")
		}
		s.shell("rm /run/storage-meter-stop")
	}
}

func TestStorageKeyPrivacy(t *testing.T) {
	s := storageGuest(t, 2)
	stop := s.monitor("knurlos-storage")
	paper := s.create(2, 2)
	stop(diskKey, paper)
	s.pipe(paper, `python3 -c '
import os,sys,stat
p="/srv/knurl/system/private/recovery"
st=os.lstat(p)
assert stat.S_ISREG(st.st_mode) and st.st_uid==0 and st.st_mode&0o077==0
assert open(p,"rb").read().strip()==sys.stdin.buffer.read()
'
if runuser -u knurlos -- test -r /srv/knurl/system/private/recovery; then exit 1; fi
btrfs subvolume show /srv/knurl/system/private
for disk in /dev/disk/by-id/ata-QEMU_HARDDISK_GUEST*; do
 f="/var/lib/knurlos-storage/headers/$(cryptsetup luksUUID "$disk").header"
 test "$(stat -c '%u:%a' "$f")" = 0:600
 cmp <(cryptsetup luksDump --dump-json-metadata "$disk") <(cryptsetup luksDump --dump-json-metadata "$f")
done`)
	logs := s.shell(`journalctl --no-pager -q
cat /etc/knurlos/disks.json /var/lib/knurlos-storage/jobs.json
if test -f /srv/knurl/system/settings.json; then cat /srv/knurl/system/settings.json; fi`)
	for _, key := range []string{paper, diskKey} {
		if strings.Contains(logs, key) {
			t.Fatal("secret in log or portable settings")
		}
	}
}

func TestStorageKeyMemory(t *testing.T) {
	for _, n := range []int{1, 4} {
		t.Run(fmt.Sprint(n), func(t *testing.T) {
			s := storageGuest(t, n)
			stop := s.monitor("knurlos-storage")
			s.create(n, min(n, 2))
			stop()
			s.shell(`for disk in /dev/disk/by-id/ata-QEMU_HARDDISK_GUEST*; do
cryptsetup luksDump --dump-json-metadata "$disk" | python3 -c '
import json,sys
slots=json.load(sys.stdin)["keyslots"]
assert len(slots)>=2
for slot in slots.values():
 kdf=slot["kdf"]
 assert kdf["type"]=="argon2id" and 0<kdf["memory"]<=512*1024'
done`)
			s.PowerCut()
			s.Start()
			stop = s.monitor("knurlos-open")
			s.openAs("passphrase", diskKey)
			stop()
		})
	}
}

func (s *storageLab) migration() (legacyVolume, fields) {
	s.t.Helper()
	// The copy needs real data extents even on a filesystem that can
	// store very small files entirely in its metadata.
	v := s.existing("ext4", "dd if=/dev/urandom of=Photos/movie bs=1M count=16 status=none; sync -f .")
	s.inspectBlank(2)
	s.preview("", 1)
	req := s.request("migrate", 2)
	req["source"] = s.member(s.scan(), 1).ID
	req["copies"] = 1
	body, _ := s.ready(req)
	return v, body
}

func TestStorageMigration(t *testing.T) {
	t.Run("comparison", func(t *testing.T) {
		s := storageGuest(t, 2)
		s.barrier(boundary{"cp", "-a", 1, true})
		v, body := s.migration()
		before := s.writes(device(1))
		r := s.arrived(s.submit(body))
		s.shell(`cd /srv/knurl/files
printf 'external edit' >>.incoming-*/Photos/sample
sync -f .
touch /run/test-barrier/release`)
		if got := s.wait(r, "needs_review", "failed"); got.Problem != "verification" {
			t.Fatal("changed copy was not detected", got)
		}
		s.shell("test ! -e /etc/knurlos/disks.json; test ! -e /srv/knurl/files/import")
		s.noWrites(before, device(1))
		s.checkLegacy(v, false)
	})
	t.Run("writer", migrationWriter)
}
func migrationWriter(t *testing.T) {
	s := storageGuest(t, 2)
	v, body := s.migration()
	// A writer arrives after review. Refuse the stale source. A new plan
	// must measure the changed file before copying it.
	s.shell("mount " + device(1) + " /mnt/fixture\nsystemd-run -q --unit=edit bash -ec 'exec 3>>/mnt/fixture/Photos/sample; echo update >&3; touch /run/writer-open; exec sleep 120'\ntimeout 15 bash -c 'until test -e /run/writer-open; do sleep .05; done'")
	s.api(s.owner, "/confirm", body, nil, 409)
	s.shell("systemctl stop edit; sync -f /mnt/fixture")
	v.manifest = s.shell("cd /mnt/fixture\n" + manifest)
	s.shell("umount /mnt/fixture; udevadm settle")
	before := s.writes(device(1))
	s.preview("", 1)
	req := s.request("migrate", 2)
	req["source"] = s.member(s.scan(), 1).ID
	req["copies"] = 1
	body, _ = s.ready(req)
	s.finish(body)
	if got := s.shell("cd /srv/knurl/files/import\n" + manifest); got != v.manifest {
		t.Fatalf("wrong data, rights or links\n%s\n%s", got, v.manifest)
	}
	s.noWrites(before, device(1))
	s.checkLegacy(v, false)
}

func TestStorageAdd(t *testing.T) {
	s := storageGuest(t, 3)
	paper := s.create(1, 1)
	want := s.writeSample()
	s.shell(`systemd-run -q --unit=writer bash -ec '
cd /srv/knurl
while :; do date +%s%N >live; sync live; sleep .1; done'
timeout 10 bash -c 'until test -s /srv/knurl/live; do sleep .05; done'`)
	for _, n := range []int{2, 3} {
		s.inspectBlank(n)
		req := s.request("add", n)
		req["copies"] = n - 1
		body, _ := s.ready(req)
		r := s.submit(body)
		start := s.shell("stat -c %y /srv/knurl/live")
		s.wait(r, "complete")
		if start == s.shell("systemctl is-active --quiet writer; stat -c %y /srv/knurl/live") || !s.keyWorks(paper, n) {
			t.Fatal("writer stopped or new key missing")
		}
		s.profiles(n, n-1)
		req = s.request("convert", rangeOf(n)...)
		req["copies"] = n
		body, _ = s.ready(req)
		s.finish(body)
		s.profiles(n, n)
		s.checkSample(want)
	}
	req := s.request("convert", 1, 2, 3)
	req["copies"] = 2
	body, _ := s.ready(req)
	body["slide"] = false
	s.api(s.owner, "/confirm", body, nil, 400)
	s.profiles(3, 3)
	body["slide"] = true
	s.finish(body)
	s.profiles(3, 2)
	s.checkSample(want)
}

func TestStorageReplace(t *testing.T) {
	s := storageGuest(t, 5, 2<<30, 2<<30, 1<<30, 2<<30, 2<<30)
	paper := s.create(2, 2)
	want := s.writeSample()
	s.inspectBlank(3, 4, 5)
	inv := s.scan()
	source := s.member(inv, 1)
	req := s.request("replace", 3)
	req["source"] = source.ID
	before := s.writes(device(3))
	var p review
	if s.api(s.owner, "/plan", req, &p, 200, 409) == 200 {
		body := s.authorize(p)
		body["slide"], body["secret"] = true, diskKey
		s.wait(s.submit(body), "failed")
	}
	s.noWrites(before, device(3))
	req = s.request("replace", 4)
	req["source"] = source.ID
	body, _ := s.ready(req)
	s.finish(body)
	s.profiles(2, 2)
	s.checkSample(want)
	if !s.keyWorks(paper, 4) || s.member(s.scan(), 1).State == "managed" {
		t.Fatal("wrong replacement identity")
	}
	old := slices.Clone(s.disks)
	lost := s.member(s.scan(), 2)
	s.disconnect([]int{2})
	s.inspectBlank(5)
	req = s.request("replace", 5)
	req["source"] = fmt.Sprintf("missing-%d", lost.Number)
	body, _ = s.ready(req)
	s.finish(body)
	s.profiles(2, 2)
	s.checkSample(want)
	s.PowerCut()
	s.disks = old
	s.Start()
	if s.member(s.scan(), 2).State == "managed" {
		t.Fatal("stale member rejoined")
	}
	s.openAs("passphrase", diskKey)
	s.checkSample(want)
}

func TestStorageRestore(t *testing.T) {
	old := storageGuest(t, 1)
	old.create(1, 1)
	want := old.writeSample()
	old.shell("test -s /srv/knurl/system/settings.json; sync")
	old.unchanged(old.guard, guardDevice)
	old.PowerCut()
	// Link only the disposable SATA file. The second VM receives a fresh
	// Debian image, TLS certificate, session database and setup code.
	s := storageGuestAs(t, "sam", 0)
	s.PowerCut()
	d := old.disks[0]
	if err := os.Link(old.file(d.serial+".img"), s.file(d.serial+".img")); err != nil {
		t.Fatal(err)
	}
	s.disks = append([]disk{d}, s.disks...)
	s.Start()
	previous := s.browser(t, 443)
	previous.http.Jar = old.owner.http.Jar
	previous.wantStranger()
	s.owner.wantPerson("sam")
	edit := func(script string) {
		t.Helper()
		s.pipe(diskKey, "cryptsetup open --key-file=- "+device(1)+" prior\n"+`mount /dev/mapper/prior /mnt/fixture
cd /mnt/fixture/system
`+script+`
sync -f .
cd /
umount /mnt/fixture
cryptsetup close prior
udevadm settle`)
	}
	for _, bad := range []string{
		`cp settings.json /root/valid
sed -i -E 's/"version":[[:space:]]*1/"version":999/' settings.json
grep -q 999 settings.json`,
		`rm settings.json; ln -s /etc/passwd settings.json`,
	} {
		edit(bad)
		before := s.hash(device(1))
		req := s.request("preview", 1)
		delete(req, "action")
		req["secret"] = diskKey
		var p folders
		s.api(s.owner, "/preview", req, &p, 200, 400, 409)
		if p.Restore != nil {
			t.Fatal("unsafe settings offered")
		}
		s.shell("test ! -e /etc/knurlos/disks.json")
		s.unchanged(before, device(1))
	}
	edit("rm settings.json; cp /root/valid settings.json")
	before := s.hash(device(1))
	p := s.preview(diskKey, 1)
	if p.Restore == nil || p.Restore.Owner != "alex" || p.Restore.At.IsZero() {
		t.Fatal("no review of previous owner and settings")
	}
	s.unchanged(before, device(1))
	body, _ := s.ready(s.request("restore", 1))
	s.finish(body)
	s.owner.wantPerson("sam")
	previous.wantStranger()
	s.shell(`test ! -f /var/lib/knurlos-gate/setting.json
python3 - <<'PY'
import json
cfg=json.load(open('/etc/knurlos/disks.json'))
assert not cfg.get('units') and len(cfg['members'])==1
PY`)
	s.PowerCut()
	s.Start()
	s.openAs("passphrase", diskKey)
	s.checkSample(want)
}

func TestStorageCare(t *testing.T) {
	s := storageGuest(t, 1)
	paper := s.create(1, 1)
	// QEMU's SATA firmware cannot simulate SMART standby. Change only the
	// smartctl seen by the care unit. Keep the real disks, scheduler and scrub.
	s.shell(`systemctl is-enabled knurlos-care.timer
systemctl stop knurlos-care.timer
mkdir -p /run/systemd/system/knurlos-care.service.d
cat >/opt/standby <<'SH'
#!/bin/sh
case "$*" in
 *--nocheck=standby,3*) ;;
 *) exit 4 ;;
esac
case "$(cat /run/drive-state)" in
 asleep) echo '{"smartctl":{"exit_status":3,"messages":[{"string":"Device is in STANDBY mode"}]}}'; exit 3 ;;
 failed) case "$*" in *--test=short*) echo '{"smartctl":{"exit_status":4}}'; exit 4 ;; esac ;;
esac
echo '{"smartctl":{"exit_status":0},"smart_status":{"passed":true}}'
SH
chmod 755 /opt/standby
printf '[Service]\nBindReadOnlyPaths=/opt/standby:/usr/sbin/smartctl\n' >/run/systemd/system/knurlos-care.service.d/test.conf
echo asleep >/run/drive-state
systemctl daemon-reload
sync`)
	const read = `d=$(basename "$(readlink -f /dev/disk/by-id/ata-QEMU_HARDDISK_GUEST0001)")
awk '{print $3,$7}' /sys/class/block/$d/stat`
	before := s.shell(read)
	s.shell("systemctl start knurlos-care.service")
	for range 3 {
		care := s.scan().Summary.Care
		if care.State != "deferred" || care.Problem != "asleep" {
			t.Fatalf("standby result %+v", care)
		}
	}
	if got := s.shell(read); got != before {
		t.Fatalf("standby I/O %s -> %s", before, got)
	}
	s.shell("echo awake >/run/drive-state; systemctl start knurlos-care.service")
	first := s.scan().Summary
	if first.Care.State != "complete" || first.Care.File != "complete" || first.Care.Recovery != "complete" || first.Care.Self != "started" || first.LastCheck.IsZero() || !first.Paper {
		t.Fatalf("automatic result %+v", first)
	}
	s.api(s.owner, "/testpaper", fields{"password": password, "secret": diskKey, "index": 1, "group": paper[:6]}, nil, 204)
	next := s.scan().Summary
	if !next.LastCheck.Equal(first.LastCheck) || next.LastManualCheck.IsZero() {
		t.Fatal("manual and automatic checks are indistinguishable")
	}
	s.shell("date -s '+8 days'; echo failed >/run/drive-state; systemctl start knurlos-care.service || true")
	if got := s.scan().Summary.Care; got.State != "failed" || got.Problem == "" || got.Self != "failed" {
		t.Fatalf("no weekly failure %+v", got)
	}
	s.shell("date -s '+24 days'; echo awake >/run/drive-state; systemctl start knurlos-care.service")
	s.owner.want("POST", "/api/signin", map[string]string{"name": "alex", "password": password}, 200, "alex")
	last := s.scan().Summary
	if !last.LastCheck.After(first.LastCheck) || !last.LastManualCheck.Equal(next.LastManualCheck) {
		t.Fatalf("monthly result %+v", last)
	}
}

func keepACL(t *testing.T) {
	s := storageGuest(t, 1)
	v := s.existing("ext4", "setfacl -m m::r-- Photos")
	selectPhotos := func() fields {
		t.Helper()
		seen := s.preview("", 1)
		for _, f := range seen.Folders {
			if f.Name == "Photos" {
				req := s.request("keep", 1)
				req["folders"] = []string{f.ID}
				return s.authorize(s.plan(req))
			}
		}
		t.Fatal("no Photos folder")
		return nil
	}
	before := s.writes(device(1))
	r := s.wait(s.submit(selectPhotos()), "failed")
	if r.Problem != "permissions" {
		t.Fatal("wrong ACL refusal", r)
	}
	s.noWrites(before, device(1))
	s.shell("mount " + device(1) + " /mnt/fixture; setfacl -m m::r-x /mnt/fixture/Photos; sync -f /mnt/fixture; umount /mnt/fixture")
	s.finish(selectPhotos())
	s.shell(v.open)
	got := s.shell(`cd /mnt/fixture
test -d knurlos
test "$(stat -c %u:%g Photos)" = 1201:1202
getfacl -c Photos | grep -qx 'group:knurlos-files:r-x'
getfacl -nc Photos | grep -qx 'user:1203:r-x'
` + manifest)
	for row := range strings.Lines(v.manifest) {
		if !strings.HasPrefix(row, `["Photos",`) && !strings.Contains(got, row) {
			t.Fatalf("changed unrelated rights %s", row)
		}
	}
	s.shell("umount /mnt/fixture")
}

func (s *storageLab) dirty(kind string) {
	s.t.Helper()
	args := ""
	if kind == "btrfs" {
		args = "-o commit=300 "
	}
	// Sync the old tree before creating a journal-only update. Do not
	// unmount the disk. The next boot must not replay anything by itself.
	s.shell("mount " + args + device(1) + " /mnt/fixture\n" + `cd /mnt/fixture
sync -f .
mkdir pending
python3 - <<'PY'
import os
with open("pending/last","wb") as f:
 f.write(os.urandom(16384))
 f.flush()
 os.fsync(f.fileno())
os.fsync(os.open("pending",os.O_DIRECTORY))
PY`)
	s.PowerCut()
	s.Start()
	s.shell("dev=" + device(1) + "\n" + map[string]string{
		"ext4": `dumpe2fs -h "$dev" 2>/dev/null | grep needs_recovery`,
		"xfs": `status=0
xfs_repair -n -m 128 "$dev" >/run/xfs-status 2>&1 || status=$?
if [ "$status" != 2 ]; then grep -Ei 'valuable metadata|dirty log|needs to be replayed' /run/xfs-status; fi`,
		"btrfs": `btrfs inspect-internal dump-super "$dev" | awk '$1=="log_root" && $2>0 {dirty=1} END{exit !dirty}'`,
	}[kind])
}
