package vm

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"
)

// Inject an interlock in *only* the storage unit's mount namespace. The real
// tool still receives its original arguments, standard input and descriptors.
// /run vanishes with the power cut. No test hook exists in the shipped binary.
type boundary struct {
	tool, match string
	occurrence  int
	after       bool
}

func (b boundary) name() string {
	edge := "before"
	if b.after {
		edge = "after"
	}
	return fmt.Sprintf("%s_%s_%s_%d", edge, b.tool, b.match, b.occurrence)
}

func (s *storageLab) barrier(b boundary) {
	s.t.Helper()
	s.t.Log("fault point", b.name())
	s.shell(fmt.Sprintf(`
install -d -m 700 /opt/test-barrier /run/test-barrier /run/systemd/system/knurlos-storage.service.d
cd /opt/test-barrier
tool=$(command -v %s)
cp -L "$tool" "./$(basename "$tool")"
cat >wrapper <<'WRAP'
#!/bin/bash
set -eu
d=/run/test-barrier
real="/opt/test-barrier/$(basename "$0")"
if [[ " $* " != *'%s'* ]]; then exec "$real" "$@"; fi
echo 1 >>"$d/count"
if [[ $(wc -l <"$d/count") != %d ]]; then exec "$real" "$@"; fi
hold() {
 touch "$d/arrived"
 while [[ ! -f "$d/release" ]]; do sleep .05; done
}
if %t; then "$real" "$@"; hold; else hold; exec "$real" "$@"; fi
WRAP
chmod 700 wrapper
printf '[Service]\nBindReadOnlyPaths=/opt/test-barrier/wrapper:%%s\n' "$tool" >/run/systemd/system/knurlos-storage.service.d/fault.conf
systemctl stop knurlos-storage.service
systemctl daemon-reload
systemctl show knurlos-storage -p BindReadOnlyPaths | grep -q test-barrier`, b.tool, b.match, b.occurrence, b.after))
}
func (s *storageLab) arrived(r storageReceipt) storageReceipt {
	s.t.Helper()
	for end := time.Now().Add(3 * time.Minute); time.Now().Before(end); {
		if _, err := s.Run("sudo timeout 1 bash -c 'until test -f /run/test-barrier/arrived; do sleep .02; done'"); err == nil {
			r = s.receipt(r.ID)
			if r.Phase != "running" && r.Phase != "verifying" && r.Phase != "confirmed" {
				s.t.Fatalf("barrier after job %+v", r)
			}
			s.t.Logf("at barrier %+v", r)
			return r
		}
		r = s.receipt(r.ID)
		if slices.Contains([]string{"failed", "needs_review", "complete", "paused"}, r.Phase) {
			break
		}
	}
	s.t.Fatalf("operation missed the barrier %+v", r)
	return r
}
func (s *storageLab) cutAt(body fields) storageReceipt {
	s.t.Helper()
	return s.restartAt(body, s.arrived(s.submit(body)))
}
func (s *storageLab) restartAt(body fields, r storageReceipt) storageReceipt {
	s.t.Helper()
	s.PowerCut()
	s.Start()
	s.owner.wantPerson("alex")
	var devices []string
	for _, d := range s.disks {
		if d.kind == "sata" {
			devices = append(devices, atDisk+d.serial)
		}
	}
	before := s.writes(devices...)
	s.api(s.owner, "/confirm", body, nil, 409)
	// The same owner in a fresh session can inspect the interrupted job.
	// Neither session may replay an old confirmation.
	s.owner = s.browser(s.t, 443)
	s.owner.http.Timeout = time.Minute
	s.owner.want("POST", "/api/signin", map[string]string{"name": "alex", "password": password}, 200, "alex")
	s.api(s.owner, "/confirm", body, nil, 409)
	got := s.receipt(r.ID)
	if got.Phase != "needs_review" && got.Phase != "paused" || got.Member != r.Member || got.Step != r.Step || got.Problem == "" {
		s.t.Fatalf("lost interrupted operation %+v after %+v", got, r)
	}
	s.recheck(got, "needs_review")
	s.shell("! systemctl is-active --quiet knurlos-data.target && ! mountpoint -q /srv/knurl")
	s.noWrites(before, devices...)
	return got
}

func TestStorageSetupCut(t *testing.T) {
	for _, point := range []boundary{
		{"cryptsetup", "luksFormat", 1, false}, // approval, before any header
		{"cryptsetup", "luksFormat", 1, true},
		{"cryptsetup", "luksFormat", 2, false},
		{"cryptsetup", "luksFormat", 2, true},
		// Match the write, never the earlier "-O list-all" query.
		{"mkfs.btrfs", "-q -d", 1, false}, {"mkfs.btrfs", "-q -d", 1, true},
		{"systemd-mount", "", 1, false}, {"systemd-mount", "", 1, true},
		// The sync immediately precedes registration. The next systemctl
		// call follows it and starts the data target.
		{"btrfs", "filesystem sync", 1, true},
		{"systemctl", "start knurlos-data.target", 1, false}, {"systemctl", "start knurlos-data.target", 1, true},
	} {
		t.Run(point.name(), func(t *testing.T) {
			s := storageGuest(t, 2)
			var before string
			if point.tool == "cryptsetup" && point.occurrence == 1 && !point.after {
				before = s.hash(device(1), device(2))
			}
			s.barrier(point)
			body, _ := s.createBody(2, 2)
			interrupted := s.cutAt(body)
			if point.tool == "mkfs.btrfs" && interrupted.Step != "filesystem" {
				t.Fatal("missed filesystem boundary", interrupted)
			}
			if point.tool == "cryptsetup" && point.occurrence == 1 && !point.after {
				s.unchanged(before, device(1), device(2))
				// The blank disks are eligible again, but the durable receipt
				// must stop a second erase even with a new paper and approval.
				counts := s.writes(device(1), device(2))
				replacement, _ := s.createBody(2, 2)
				var refused struct{ Error string }
				s.api(s.owner, "/confirm", replacement, &refused, 409)
				if refused.Error != "needs_review" {
					t.Fatal("missing interrupted job conflict", refused.Error)
				}
				s.recheck(interrupted, "needs_review")
				s.noWrites(counts, device(1), device(2))
			}
			if point.tool == "cryptsetup" && point.occurrence == 1 {
				// Only an explicit owner inspection can clear an unwritten
				// first format. A written header always requires review.
				counts := s.writes(device(1), device(2))
				request := fields{"id": interrupted.ID, "inspect": true}
				s.api(s.owner, "/recheck", request, nil, 403)
				request["password"] = password
				var inspected storageReceipt
				s.api(s.owner, "/recheck", request, &inspected, 200)
				want := "failed"
				if point.after {
					want = "needs_review"
				}
				if inspected.ID != interrupted.ID || inspected.Phase != want || inspected != s.receipt(interrupted.ID) {
					t.Fatalf("unsafe abandonment of first format %+v", inspected)
				}
				s.noWrites(counts, device(1), device(2))
			}
			if point.tool == "btrfs" {
				s.shell("test ! -f /etc/knurlos/disks.json")
			}
			if point.tool == "systemctl" {
				s.shell("test -s /etc/knurlos/disks.json")
			}
			// No automatic second format during discovery or a later boot.
			snapshot := s.headerEvidence()
			s.scan()
			s.PowerCut()
			s.Start()
			if got := s.headerEvidence(); got != snapshot {
				t.Fatal("setup repeated an irreversible operation after reboot")
			}
			if point.tool == "systemctl" {
				s.openAs("passphrase", diskKey)
				s.profiles(2, 2)
				s.recheck(interrupted, "complete")
				if s.headerHashes() != snapshot {
					t.Fatal("recheck changed a header")
				}
			}
		})
	}
}

func TestStorageStale(t *testing.T) {
	s := storageGuest(t, 2)
	v := s.existing("ext4", "")
	s.preview("", 1)
	body := s.authorize(s.plan(s.request("keep", 1)))
	s.shell("mount -o ro,noload " + device(1) + " /mnt/fixture")
	before := s.writes(v.devices...)
	s.api(s.owner, "/confirm", body, nil, 409)
	s.noWrites(before, v.devices...)
	s.shell("umount /mnt/fixture")
	s.preview("", 1)
	body = s.authorize(s.plan(s.request("keep", 1)))
	s.shell("mkfs.ext4 -q -U $(blkid -s UUID -o value " + device(1) + ") " + device(2) + "; udevadm trigger --action=change --subsystem-match=block; udevadm settle")
	before = s.writes(device(1), device(2))
	s.api(s.owner, "/confirm", body, nil, 409)
	s.noWrites(before, device(1), device(2))
	s.shell("wipefs -a " + device(2) + "; udevadm trigger --action=change --subsystem-match=block; udevadm settle")
	s.preview("", 1)
	body = s.authorize(s.plan(s.request("keep", 1)))
	before = s.hash(device(1))
	// Reuse the path with a new disk sequence after deleting the original.
	s.shell(`d=$(basename "$(readlink -f ` + device(1) + `)")
echo 1 >/sys/class/block/$d/device/delete
udevadm settle
for scan in /sys/class/scsi_host/host*/scan; do echo '- - -' >"$scan"; done
udevadm settle
test -b ` + device(1))
	s.api(s.owner, "/confirm", body, nil, 409)
	s.unchanged(before, device(1))
}

func TestStorageRetry(t *testing.T) {
	s := storageGuest(t, 1)
	v := s.existing("ext4", "")
	s.preview("", 1)
	body := s.authorize(s.plan(s.request("keep", 1)))
	// Drop the first response before either tab receives a receipt.
	rawBody, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := s.owner.http.Post(s.owner.base+storageAPI+"/confirm", "application/json", bytes.NewReader(rawBody))
	if err != nil {
		t.Fatal(err)
	}
	s.Cable(false)
	resp.Body.Close()
	s.Cable(true)
	if resp.StatusCode != http.StatusAccepted {
		t.Fatal("initial submission failed", resp.StatusCode)
	}
	first := storageReceipt{ID: body["id"].(string)}
	for end := time.Now().Add(35 * time.Second); ; time.Sleep(200 * time.Millisecond) {
		if _, err := s.Run("true"); err == nil {
			break
		}
		if time.Now().After(end) {
			t.Fatal("network did not return after reconnect")
		}
	}
	s.shell("systemctl restart knurlos-helper.service")
	second := s.browser(t, 443)
	second.http.Jar = s.owner.http.Jar
	for _, tab := range []*browser{s.owner, second} {
		var r storageReceipt
		s.api(tab, "/confirm", body, &r, 202)
		if r.ID != first.ID {
			t.Fatal("duplicate operation", r)
		}
	}
	s.wait(first, "complete")
	var history []storageReceipt
	raw := s.shell("cat /var/lib/knurlos-storage/jobs.json")
	if json.Unmarshal([]byte(raw), &history) != nil || len(history) != 1 || history[0].ID != first.ID || history[0].Phase != "complete" {
		t.Fatal("duplicate or incomplete history")
	}
	s.checkLegacy(v, true)
}

func TestStorageFull(t *testing.T) {
	t.Run("data", func(t *testing.T) {
		s := storageGuest(t, 2)
		s.barrier(boundary{"cp", "-a", 1, false})
		v, body := s.migration()
		before := s.writes(device(1))
		r := s.arrived(s.submit(body))
		s.shell(`cd /srv/knurl
for size in 128M 8M 1M 64K 4K; do
 while fallocate -l "$size" "reserve-$size-$RANDOM-$RANDOM" 2>/run/last-error; do :; done
 grep -q 'No space left' /run/last-error
done
touch /run/test-barrier/release`)
		if got := s.wait(r, "needs_review", "failed"); got.Problem != "space" {
			t.Fatal("wrong full-volume result", got)
		}
		s.shell("test ! -e /etc/knurlos/disks.json; test ! -e /srv/knurl/files/import")
		s.noWrites(before, device(1))
		s.checkLegacy(v, false)
	})
	t.Run("journal", func(t *testing.T) {
		s := storageGuest(t, 1)
		s.existing("ext4", "")
		s.preview("", 1)
		body := s.authorize(s.plan(s.request("keep", 1)))
		before := s.writes(device(1))
		s.shell(`systemctl stop knurlos-storage.service
mount -t tmpfs -o size=64k tmpfs /var/lib/knurlos-storage
dd if=/dev/zero of=/var/lib/knurlos-storage/full bs=4K count=16 status=none`)
		var result struct{ Error string }
		s.api(s.owner, "/confirm", body, &result, 503)
		if result.Error != "journal" {
			t.Fatal("wrong failure", result)
		}
		s.noWrites(before, device(1))
	})
}

func TestStorageHang(t *testing.T) {
	s := storageGuest(t, 1)
	s.barrier(boundary{"cryptsetup", "luksFormat", 1, false})
	body, _ := s.createBody(1, 1)
	r := s.arrived(s.submit(body))
	s.Hang(serial(1), true)
	defer s.Hang(serial(1), false)
	s.shell("touch /run/test-barrier/release")
	// Wait until the kernel reports a write in flight, not an arbitrary delay.
	s.shell(`d=$(basename "$(readlink -f ` + device(1) + `)")
timeout 40 bash -c 'until awk "{exit !(\$2 > 0)}" "$1"; do sleep .03; done' sh "/sys/class/block/$d/inflight"`)
	start := time.Now()
	summary := s.scan()
	if time.Since(start) > 5*time.Second || summary.Job == nil || summary.Job.ID != r.ID || summary.Summary.Verified {
		t.Fatal("unresponsive or falsely verified while blocked")
	}
	s.api(s.owner, "/preview", fields{"revision": summary.Revision, "ids": []string{s.member(summary, 1).ID}}, nil, 409)
	s.Hang(serial(1), false)
	s.wait(r, "complete", "needs_review")
}

func TestStorageKeyCut(t *testing.T) {
	base := freezeStorage(t, 2)
	t.Run("passphrase/before_missing", func(t *testing.T) {
		s := base.guest(t)
		s.disconnect([]int{2})
		before := s.writes(device(1))
		req := s.request("passphrase", 1)
		var p review
		if s.api(s.owner, "/plan", req, &p, 200, 409) == 200 {
			body := s.authorize(p)
			body["secret"], body["next"], body["slide"] = diskKey, "another key value", true
			s.wait(s.submit(body), "failed")
		}
		s.noWrites(before, device(1))
	})
	for _, action := range []string{"passphrase", "recovery"} {
		for _, tool := range []string{"luksAddKey", "--test-passphrase", "luksKillSlot", "luksHeaderBackup"} {
			for _, member := range []int{1, 2} {
				for _, after := range []bool{false, true} {
					point := boundary{"cryptsetup", tool, member, after}
					// Initial key checks have no assigned next slot. Match only the
					// new slot on the freshly created two-slot fixture.
					if tool == "--test-passphrase" {
						point.match = "--test-passphrase --type=luks2 --tries=1 --key-file=- --key-slot=2"
					}
					t.Run(action+"/"+point.name(), func(t *testing.T) {
						s := base.guest(t)
						paper, want := base.paper, base.files
						s.barrier(point)
						body, next := s.ready(s.request(action, 1, 2))
						old, survivor := paper, diskKey
						if action == "passphrase" {
							next = "new test access"
							body["next"] = next
							old, survivor = diskKey, paper
						}
						r := s.cutAt(body)
						for i := 1; i <= 2; i++ {
							had, has := s.keyWorks(old, i), s.keyWorks(next, i)
							if !s.keyWorks(survivor, i) || !had && !has || r.Member != s.member(s.scan(), member).Number {
								t.Fatalf("member %d lost access or evidence %+v", i, r)
							}
							changed := i < member || i == member && after
							wantOld := tool != "luksKillSlot" || !changed
							wantNew := tool != "luksAddKey" || changed
							if tool == "luksHeaderBackup" {
								// Each member gets a header backup immediately after
								// its new slot. The next member still has only its old
								// slot on both sides of this backup.
								wantNew = i <= member
								if r.Step != "stage" {
									t.Fatalf("wrong header checkpoint %s", r.Step)
								}
							}
							if had != wantOld || has != wantNew {
								t.Fatalf("member %d: old=%v new=%v, want old=%v new=%v", i, had, has, wantOld, wantNew)
							}
							t.Logf("member %d: old %v, new %v", i, had, has)
						}
						if action == "recovery" {
							s.openAs("passphrase", survivor)
						} else {
							s.openAs("recovery", survivor)
						}
						s.checkSample(want)
						s.recheck(r, "needs_review")
						if action == "passphrase" && tool == "luksAddKey" && member == 1 && after {
							s.resumePassphrase(r, next, want)
						}
					})
				}
			}
		}
	}
}

func (s *storageLab) disconnect(indices []int) {
	s.t.Helper()
	s.PowerCut()
	s.disks = slices.DeleteFunc(s.disks, func(d disk) bool {
		return slices.ContainsFunc(indices, func(i int) bool { return d.serial == serial(i) })
	})
	s.Start()
}

func TestStorageRemove(t *testing.T) {
	s := storageGuest(t, 2)
	s.create(2, 2)
	want := s.writeSample()
	const assets = `sha256sum /etc/fstab /etc/knurlos/disks.json /var/lib/knurlos-storage/headers/*.header`
	before := s.shell(assets)
	s.shell("apt-get install -y ./newer.deb; apt-get remove -y knurlos; sync")
	s.PowerCut()
	s.Start()
	if s.shell(assets) != before {
		t.Fatal("recovery assets changed on removal")
	}
	for i := 1; i <= 2; i++ {
		s.pipe(diskKey, fmt.Sprintf("cryptsetup open --key-file=- %s manual-%d", device(i), i))
	}
	s.shell("mkdir -p /srv/knurl; udevadm settle; mount -o ro,nologreplay /dev/mapper/manual-1 /srv/knurl; systemctl is-active --quiet ssh")
	s.checkSample(want)
}

func TestStorageDamage(t *testing.T) {
	t.Run("survivor", func(t *testing.T) {
		s := storageGuest(t, 3)
		s.create(2, 2)
		inv := s.scan()
		survivor, lost, spare := s.member(inv, 1), s.member(inv, 2), s.member(inv, 3)
		const identities = "cat /etc/knurlos/disks.json; cryptsetup luksUUID "
		original := s.shell(identities + device(1))
		// Locate one confirmed extent on both verified mappings. Damage
		// only the survivor while offline, so a read cannot repair it.
		first, second := s.mapping(1), s.mapping(2)
		s.shell(fmt.Sprintf(`dd if=/dev/urandom of=/srv/knurl/witness bs=256K count=1 conv=fsync status=none
sync -f /srv/knurl
head -c 4096 /srv/knurl/witness >/run/witness
systemctl stop knurlos-data.target
umount /srv/knurl
python3 - <<'PY'
import os
needle=open('/run/witness','rb').read()
assert len(needle)==4096
def locate(dev):
    while chunk:=dev.read(4194304):
        offset=chunk.find(needle)
        if offset!=-1: return dev.tell()-len(chunk)+offset
    raise AssertionError("mirror lacks the witness")
with open('%s','r+b',buffering=0) as kept, open('%s','rb',buffering=0) as peer:
    start=locate(kept)
    other=locate(peer)
    kept.seek(start)
    kept.write(bytes([needle[0]^1]))
    os.fsync(kept.fileno())
    assert os.pread(kept.fileno(),4096,start)!=needle
    assert os.pread(peer.fileno(),4096,other)==needle
PY
sync`, first, second))
		s.disconnect([]int{2})
		counts := s.writes(device(3))
		if !strings.HasSuffix(counts, " 0 0\n") {
			t.Fatal("spare not pristine", counts)
		}
		defer s.noWrites(counts, device(3))
		s.inspectBlank(3)
		req := s.request("replace", 3)
		req["source"] = fmt.Sprintf("missing-%d", lost.Number)
		body, _ := s.ready(req)
		stopped := s.wait(s.submit(body), "failed")
		if stopped.Problem != "damage" || stopped.Step != "scrub" || stopped.Member != survivor.Number {
			t.Fatalf("wrong rejection of damaged survivor %+v", stopped)
		}
		now := s.scan()
		kept, target := s.member(now, 1), s.member(now, 3)
		if kept.ID != survivor.ID || kept.Physical != survivor.Physical || kept.Number != survivor.Number || target.ID != spare.ID || target.State != "blank" || s.shell(identities+device(1)) != original {
			t.Fatal("replacement changed the original member identities or the spare")
		}
		s.shell("test ! -b " + device(2) + "; test -z \"$(wipefs --no-act --noheadings --output TYPE " + device(3) + ")\"")
		t.Log("unchanged spare counters (device, number, sequence, sectors written and discarded)", counts)
	})
	for _, copies := range []int{1, 2} {
		t.Run(fmt.Sprint(copies), func(t *testing.T) {
			s := storageGuest(t, 2)
			s.create(2, 2)
			sum := s.shell(`dd if=/dev/urandom of=/srv/knurl/damage bs=256K count=1 conv=fsync status=none
sync -f /srv/knurl
head -c 4096 /srv/knurl/damage >/run/needle
sha256sum /srv/knurl/damage`)
			// Find the uncompressed extent by its unique contents.
			first, second := s.mapping(1), s.mapping(2)
			s.shell(fmt.Sprintf(`systemctl stop knurlos-data.target
umount /srv/knurl
python3 - <<'PY'
import os
needle=open('/run/needle','rb').read()
assert len(needle)==4096
for dev in ["%s","%s"][:%d]:
    with open(dev,'r+b',buffering=0) as f:
        matches=[]
        while chunk:=f.read(4194304):
            off=chunk.find(needle)
            if off!=-1: matches.append(f.tell()-len(chunk)+off)
        assert len(matches)==1
        with open('/run/fault-extent','a') as log: print(dev,matches[0],file=log)
        f.seek(matches[0])
        f.write(bytes([needle[0]^1]))
        os.fsync(f.fileno())
PY
mount -o noatime,nodev,nosuid %s /srv/knurl
systemctl start knurlos-data.target`, first, second, copies, first))
			body, _ := s.ready(s.request("check", 1, 2))
			r := s.submit(body)
			if copies == 1 {
				s.wait(r, "complete")
				care := s.scan().Summary.Care
				t.Logf("reported corrected errors %d", care.Repaired)
				if care.Repaired == 0 || care.File != "complete" {
					t.Fatal("no verified repair", care)
				}
				// Reading the file first can itself repair a bad copy. Check
				// the exact damaged extent before any filesystem read.
				s.shell(`sync -f /srv/knurl
python3 - <<'PY'
needle=open('/run/needle','rb').read()
for line in open('/run/fault-extent'):
    device,offset=line.split()
    with open(device,'rb',buffering=0) as f:
        f.seek(int(offset))
        assert f.read(len(needle))==needle
PY`)
				if s.shell("sha256sum /srv/knurl/damage") != sum {
					t.Fatal("repaired data differs")
				}
			} else {
				if stopped := s.wait(r, "failed", "needs_review"); stopped.Problem == "" {
					t.Fatal("unreadable extent without warning")
				}
				if care := s.scan().Summary.Care; care.State != "failed" || care.Problem != "damage" {
					t.Fatal("unrecoverable file requires an explicit warning", care)
				}
				if _, err := s.Run("sudo sha256sum /srv/knurl/damage"); err == nil {
					t.Fatal("fault did not damage both copies")
				}
			}
		})
	}
}

func TestStorageLoss(t *testing.T) {
	for n := 1; n <= 3; n++ {
		t.Run(fmt.Sprintf("%d_copies", n), func(t *testing.T) {
			base := freezeStorage(t, n)
			for mask := 1; mask < 1<<n; mask++ {
				var missing []int
				for i := range n {
					if mask&(1<<i) != 0 {
						missing = append(missing, i+1)
					}
				}

				t.Run(fmt.Sprint(missing), func(t *testing.T) {
					s := base.guest(t)
					want := base.files
					// Publish the reference sequence only after syncing both the
					// file and directory. Keep writing while the runner cuts power.
					s.shell(`systemd-run -q --unit=writer bash -ec '
cd /srv/knurl
mkdir writes
for n in $(seq 1 1000); do
 dd if=/dev/urandom of=writes/$n bs=64K count=1 conv=fsync status=none
 sync writes
 echo $n >/run/sequence.new
 mv /run/sequence.new /run/sequence
done'
timeout 20 bash -c 'until test -s /run/sequence; do sleep .03; done'`)
					ref := s.shell(`cd /srv/knurl/writes; n=$(cat /run/sequence); sha256sum $(seq 1 "$n"); systemctl is-active --quiet writer`)
					if ref == "" {
						t.Fatal("no confirmed writes")
					}
					t.Logf("%d confirmed writes before disk loss", strings.Count(ref, "\n"))
					s.disconnect(missing)
					u := &lab{VM: s.VM, phone: s.owner}
					p := u.waitOpen("missing")
					if p.Missing != len(missing) || u.dataTargetActive() || u.mountVerified() {
						t.Fatal("missing members not isolated", p)
					}
					if len(missing) == n {
						if p.Degraded {
							t.Fatal("recovery offered with no surviving copy")
						}
						return
					}
					if !p.Degraded {
						t.Fatal("verified read-only recovery unavailable")
					}
					approval, _ := json.Marshal(fields{"revision": p.Revision, "kind": "passphrase", "secret": diskKey, "degraded": true})
					resp, err := s.owner.http.Post(s.owner.base+"/api/unlock", "application/json", bytes.NewReader(approval))
					if err != nil {
						t.Fatal(err)
					}
					resp.Body.Close()
					if resp.StatusCode != 202 {
						t.Fatal("explicit recovery failed", resp.StatusCode)
					}
					s.shell(`timeout 60 bash -c 'until mountpoint -q /srv/knurl; do sleep .1; done'`)
					if !u.mountVerified() || !u.readOnly() || u.dataTargetActive() {
						t.Fatal("automatic writable access")
					}
					s.checkSample(want)
					s.pipe(ref, "cd /srv/knurl/writes; sha256sum -c --quiet")
				})
			}
		})
	}
}

func TestStorageJobCut(t *testing.T) {
	for _, op := range []struct{ action, tool, match string }{
		{"add", "btrfs", "device add"}, {"replace", "btrfs", "replace start"},
		{"convert", "btrfs", "balance start"}, {"migrate", "cp", "-a"}, {"check", "btrfs", "scrub start"},
	} {
		for _, after := range []bool{false, true} {
			point := boundary{op.tool, op.match, 1, after}
			t.Run(op.action+"/"+point.name(), func(t *testing.T) {
				s := storageGuest(t, 3)
				var body fields
				var reference string
				var src legacyVolume
				if op.action == "migrate" {
					s.barrier(point)
					src, body = s.migration()
					reference = s.hash(device(1))
				} else {
					s.create(2, 2)
					reference = s.writeSample()
					s.barrier(point)
					req := s.request(op.action, 1, 2)
					switch op.action {
					case "add", "replace":
						s.inspectBlank(3)
						req = s.request(op.action, 3)
						if op.action == "replace" {
							req["source"] = s.member(s.scan(), 1).ID
						} else {
							req["copies"] = 2
						}
					case "convert":
						req["copies"] = 1
					}
					body, _ = s.ready(req)
				}
				r := s.arrived(s.submit(body))
				s.shell(`pid=$(systemctl show -P MainPID knurlos-storage)
test "$pid" -gt 1
systemctl restart knurlos-panel
test "$pid" = "$(systemctl show -P MainPID knurlos-storage)"`)
				if resumed := s.receipt(r.ID); resumed != r {
					t.Fatalf("operation changed during panel restart %+v", resumed)
				}
				s.restartAt(body, r)
				if op.action == "migrate" {
					s.unchanged(reference, device(1))
					s.checkLegacy(src, false)
					s.shell("test ! -e /etc/knurlos/disks.json")
				} else if op.action == "check" || !after {
					s.openAs("passphrase", diskKey)
					s.checkSample(reference)
					if op.action == "check" {
						// The old scrub has no final result. Confirm that it is
						// stopped before requesting and verifying a fresh check.
						s.recheck(r, "failed")
						s.followUpCheck(r.ID, reference)
					}
				} else {
					// The tool finished before the membership receipt. Do not
					// trust the old registration to choose the surviving disks.
					set := map[string][]int{"add": {1, 2, 3}, "replace": {2, 3}, "convert": {1, 2}}
					s.confirmCopy(reference, set[op.action]...)
				}
			})
		}
	}
}

// Check each full LUKS header and reject any writes or discards since boot,
// including repeated writes that leave a byte-for-byte identical header.
func (s *storageLab) headerEvidence() string {
	s.t.Helper()
	s.shell(`for dev in /dev/disk/by-id/ata-QEMU_HARDDISK_GUEST*; do
  d=$(basename "$(readlink -f "$dev")")
  awk '{if ($7 || $14) exit 1}' /sys/class/block/$d/stat
done`)
	return s.headerHashes()
}

func (s *storageLab) recheck(previous storageReceipt, phase string) {
	s.t.Helper()
	var got storageReceipt
	s.api(s.owner, "/recheck", fields{"id": previous.ID}, &got, 200)
	if got.ID != previous.ID || got.Action != previous.Action || got.Phase != phase || got != s.receipt(previous.ID) {
		s.t.Fatalf("recheck wanted %s on %+v, got %+v", phase, previous, got)
	}
	if phase == "needs_review" && (got.Step != previous.Step || got.Member != previous.Member || got.Problem == "") {
		s.t.Fatalf("lost evidence after recheck %+v", got)
	}
	if phase == "complete" && (got.Progress != 100 || got.Problem != "") {
		s.t.Fatal("unverified completion", got)
	}
}

func (s *storageLab) resumePassphrase(interrupted storageReceipt, next, want string) {
	s.t.Helper()
	body := fields{"id": interrupted.ID, "revision": s.scan().Revision, "password": password, "secret": diskKey, "next": next, "slide": true}
	var resumed storageReceipt
	s.api(s.owner, "/resume", body, &resumed, 202)
	if resumed.ID != interrupted.ID {
		s.t.Fatal("resume started another job")
	}
	s.wait(resumed, "complete")
	for _, i := range []int{1, 2} {
		if !s.keyWorks(next, i) || s.keyWorks(diskKey, i) {
			s.t.Fatalf("key retirement incomplete on member %d", i)
		}
	}
	s.checkSample(want)
	s.followUpCheck(resumed.ID, want)
}

func (s *storageLab) followUpCheck(previousID, want string) {
	s.t.Helper()
	check := s.authorize(s.plan(s.request("check", 1, 2)))
	r := s.finish(check)
	if r.ID == previousID || r.Action != "check" {
		s.t.Fatal("subsequent check did not run", r)
	}
	s.checkSample(want)
}

func (s *storageLab) confirmCopy(reference string, members ...int) {
	s.t.Helper()
	if len(members) == 0 {
		s.t.Fatal("missing physical members for comparison")
	}
	var devices, names []string
	for _, n := range members {
		devices = append(devices, device(n))
		names = append(names, fmt.Sprintf("/dev/mapper/verified-%d", n))
	}
	before := s.writes(devices...)
	for i, d := range devices {
		s.pipe(diskKey, fmt.Sprintf("cryptsetup open --readonly --type=luks2 --key-file=- %s verified-%d", d, members[i]))
	}
	s.shell("udevadm settle; btrfs device scan " + strings.Join(names, " ") + "; mount -t btrfs -o ro,nologreplay,nodev,noexec,nosuid " + names[0] + " /mnt/fixture")
	if got := s.shell("cd /mnt/fixture/sample\n" + manifest); got != reference {
		s.t.Fatal("completed copy differs after interruption")
	}
	s.shell("umount /mnt/fixture")
	for _, n := range members {
		s.shell(fmt.Sprintf("cryptsetup close verified-%d", n))
	}
	s.noWrites(before, devices...)
}
