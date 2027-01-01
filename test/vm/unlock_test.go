package vm

import (
	"bytes"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"
)

const diskKey = "  private test value  "
const recovery = "paper copy for test"

type lab struct {
	*VM
	phone  *browser
	before []string
}
type view struct {
	Revision, State             string
	Missing                     int
	Degraded, Mounted, ReadOnly bool
	Members                     []struct {
		Number       int
		Label, State string
	}
	Operation struct {
		ID, State, Problem string
		Member             int
	}
}

// Only the disposable guest provisions disks. No production code does so.
func unlockLab(t *testing.T, n int) *lab { return provision(t, n, false) }
func provision(t *testing.T, n int, different bool) *lab {
	var ds []disk
	for i := 1; i <= n; i++ {
		ds = append(ds, disk{"sata", 512 << 20, fmt.Sprintf("LOCK%d", i)})
	}
	v := server(t, ds...)
	v.Packages(slices.Concat(raidPackages, lockPackages)...)
	v.must("sudo apt-get install -y btrfs-progs cryptsetup-bin >/dev/null && command -v systemd-mount && command -v udevadm")
	cmd := v.ssh(fmt.Sprintf(`sudo bash -ec '
 IFS= read -r key; IFS= read -r paper
 all=""; members=""; sep=""
 for i in $(seq 1 %d); do
  d=/dev/disk/by-id/ata-QEMU_HARDDISK_LOCK$i
  test -b "$d"
  if [ "$i" = 2 ] && [ %t = true ]; then key="another $key"; fi
  printf %%s "$key" | cryptsetup luksFormat --type luks2 -q --pbkdf=pbkdf2 --pbkdf-force-iterations=1000 "$d" -
  printf %%s "$key" | cryptsetup open --key-file=- "$d" knurl-$i
  uuid=$(cryptsetup luksUUID "$d")
  members="$members$sep{\"number\":$i,\"serial\":\"LOCK$i\",\"uuid\":\"$uuid\"}"
  sep=,
  all="$all /dev/mapper/knurl-$i"
  printf %%s "$paper" | cryptsetup luksAddKey --pbkdf=pbkdf2 --pbkdf-force-iterations=1000 --key-file=<(printf %%s "$key") "$d" -
 done
 profile=single; if [ %d -gt 1 ];then profile=raid1;fi
 mkfs.btrfs -q -d $profile -m $profile $all
 mkdir -p /etc/knurlos /srv/knurl
 mount /dev/mapper/knurl-1 /srv/knurl
 echo sample >/srv/knurl/data
 sha256sum /srv/knurl/data
 umount /srv/knurl
 fs=$(blkid -s UUID -o value /dev/mapper/knurl-1)
 echo "{\"filesystem\":\"$fs\",\"members\":[$members],\"recovery\":\"text\"}" >/etc/knurlos/disks.json
 for i in $(seq 1 %d);do cryptsetup close knurl-$i;done
 udevadm settle;sync'`, n, different, n, n))
	cmd.Stdin = strings.NewReader(diskKey + "\n" + recovery + "\n")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("fixture failed: %v %s", err, out)
	}
	l := &lab{v, v.browser(t, 443), nil}
	for line := range strings.Lines(string(out)) {
		if strings.HasSuffix(strings.TrimSpace(line), "/srv/knurl/data") {
			l.before = strings.Fields(line)
		}
	}
	if len(l.before) != 2 {
		t.Fatal("no initial checksum")
	}
	code := find(t, setupCode, v.must("sudo apt-get install -y ./knurlos.deb 2>&1"))
	l.phone.want("POST", "/api/setup", map[string]string{"code": code, "name": "Alex", "password": password}, 201, "alex")
	v.must("sync")
	return l
}
func (l *lab) statusOpen() view {
	code, body, err := l.phone.call("GET", "/api/unlock", nil)
	var p view
	if err != nil || code != 200 || json.Unmarshal([]byte(body), &p) != nil || strings.Contains(body, "/dev/") {
		l.t.Fatalf("unlock status: %v %d %s", err, code, body)
	}
	return p
}
func (l *lab) waitOpen(state string) view {
	var p view
	for end := time.Now().Add(40 * time.Second); time.Now().Before(end); time.Sleep(300 * time.Millisecond) {
		p = l.statusOpen()
		if p.State == state || p.Operation.Problem == state {
			return p
		}
		if p.Operation.Problem != "" && p.Operation.State == "failed" {
			break
		}
	}
	l.t.Fatalf("want %s, got %+v; units: %s", state, p, l.must("sudo journalctl -q -u knurlos-open -u srv-knurl.mount -n 15 --no-pager"))
	return p
}
func (l *lab) request(p view, secret, kind string) {
	l.phone.want("POST", "/api/unlock", map[string]string{"revision": p.Revision, "secret": secret, "kind": kind}, 202, `"id"`)
}
func (l *lab) activeKeyJobs() int {
	var n int
	fmt.Sscan(l.must("pgrep -xc cryptsetup || true"), &n)
	return n
}
func (l *lab) dataTargetActive() bool {
	return strings.TrimSpace(l.must("systemctl is-active knurlos-data.target || true")) == "active"
}
func (l *lab) mountVerified() bool {
	return strings.TrimSpace(l.must("findmnt -n -M /srv/knurl -o FSTYPE || true")) == "btrfs"
}
func (l *lab) readOnly() bool {
	return strings.Contains(l.must("findmnt -n -M /srv/knurl -o FS-OPTIONS"), "ro")
}
func (l *lab) fileChecksums() []string {
	return strings.Fields(l.must("sudo sha256sum /srv/knurl/data"))
}
func (l *lab) auditTrail() []byte {
	return []byte(l.must("sudo journalctl -q --no-pager -u 'knurlos*' && sudo ps eww -C cryptsetup -C knurlos || true"))
}
func (l *lab) verify() {
	l.waitOpen("open")
	if !l.dataTargetActive() || !l.mountVerified() || l.readOnly() || !slices.Equal(l.before, l.fileChecksums()) {
		l.t.Fatal("wrong mount, target or contents")
	}
	for _, key := range []string{diskKey, recovery} {
		if bytes.Contains(l.auditTrail(), []byte(key)) {
			l.t.Fatal("secret in audit trail")
		}
	}
	l.t.Log("peak bytes for open: " + l.must("systemctl show knurlos-open -P MemoryPeak"))
}
func TestUnlockBoot(t *testing.T) {
	for _, n := range []int{1, 2, 4} {
		t.Run(fmt.Sprint(n), func(t *testing.T) {
			l := unlockLab(t, n)
			p := l.waitOpen("closed")
			if len(p.Members) != n || p.Revision == "" || l.dataTargetActive() {
				t.Fatal(p)
			}
			l.request(p, "wrong", "passphrase")
			p = l.waitOpen("wrong_secret")
			if l.dataTargetActive() || l.mountVerified() {
				t.Fatal("data exposed after a wrong key")
			}
			l.request(p, diskKey, "passphrase")
			if l.activeKeyJobs() > 1 {
				t.Fatal("parallel key jobs")
			}
			l.verify()
			l.PowerCut()
			l.Start()
			p = l.waitOpen("closed")
			if l.dataTargetActive() {
				t.Fatal("target started without disks")
			}
			l.request(p, recovery, "recovery")
			l.verify()
			l.must("sudo apt-get remove -y knurlos && test -f /etc/knurlos/disks.json")
			if !slices.Equal(l.before, l.fileChecksums()) {
				t.Fatal("removal changed files")
			}
		})
	}
}
func TestUnlockPowerCut(t *testing.T) {
	l := unlockLab(t, 2)
	p := l.waitOpen("closed")
	l.request(p, diskKey, "passphrase")
	l.must("for i in $(seq 1 200); do test -b /dev/mapper/knurl-1 && exit 0; sleep .02; done; exit 1")
	l.PowerCut()
	l.Start()
	next := l.waitOpen("closed")
	if next.Revision == p.Revision || l.dataTargetActive() {
		t.Fatal("bad state after boot")
	}
	l.phone.want("POST", "/api/unlock", map[string]string{"secret": diskKey, "kind": "passphrase", "revision": p.Revision}, 409, "stale")
	l.request(next, diskKey, "passphrase")
	l.verify()
}

// Hold a specific guest-side boundary. The marker and service drop-in are in tmpfs
// so the next boot uses unmodified Debian tools.
func TestUnlockMountCuts(t *testing.T) {
	l := unlockLab(t, 2)
	for _, boundary := range []string{"systemd-mount", "systemctl"} {
		l.must(fmt.Sprintf(`sudo sh -ec '
  mkdir -p /opt/test-bin /run/systemd/system/knurlos-open.service.d
  printf "[Service]\nBindReadOnlyPaths=/opt/test-bin/%[1]s:/usr/bin/%[1]s\n" >/run/systemd/system/knurlos-open.service.d/test.conf
  printf "#!/bin/sh\\ntouch /run/at-boundary\\nexec sleep 60\\n" >/opt/test-bin/%[1]s
  chmod +x /opt/test-bin/%[1]s
  systemctl daemon-reload; systemctl show knurlos-open.service -p BindReadOnlyPaths | grep -q test-bin'`, boundary))
		l.request(l.waitOpen("closed"), diskKey, "passphrase")
		l.must("for i in $(seq 1 200); do test -e /run/at-boundary && exit 0; sleep .05; done; exit 1")
		if l.dataTargetActive() || l.mountVerified() != (boundary == "systemctl") {
			t.Fatal("wrong ordering", boundary)
		}
		l.PowerCut()
		l.Start()
		l.waitOpen("closed")
		if l.mountVerified() || l.dataTargetActive() {
			t.Fatal("unexpected data after boot")
		}
	}
	l.request(l.waitOpen("closed"), diskKey, "passphrase")
	l.verify()
}

func TestUnlockSecondMemberRefuses(t *testing.T) {
	l := provision(t, 2, true)
	p := l.waitOpen("closed")
	l.request(p, diskKey, "passphrase")
	p = l.waitOpen("wrong_secret")
	if p.Operation.Member != 2 || l.dataTargetActive() || l.mountVerified() {
		t.Fatal("wrong member", p)
	}
	l.must("test ! -b /dev/mapper/knurl-1 && test ! -b /dev/mapper/knurl-2")
	l.request(p, recovery, "recovery")
	l.verify()
	l.must("sudo systemctl restart knurlos-panel")
	journal := l.must("sudo cat /var/lib/knurlos-open/activity.json")
	var entries []struct {
		ID, Result string
		At         time.Time
		Actor      int64
		Member     int
	}
	if json.Unmarshal([]byte(journal), &entries) != nil || len(entries) != 2 || entries[0].Member != 2 || entries[0].Result != "wrong_secret" || entries[1].Result != "done" || entries[0].Actor == 0 || entries[1].Actor != entries[0].Actor || entries[0].At.IsZero() || entries[0].ID == entries[1].ID || strings.Contains(journal, recovery) || strings.Contains(journal, diskKey) {
		t.Fatal("incomplete or sensitive activity after restart")
	}
}

// Stop only the operation after all key attempts. A deliberate resume must
// finish the existing work without another call that consumes a passphrase.
func TestUnlockInterrupted(t *testing.T) {
	l := unlockLab(t, 2)
	for _, boundary := range []string{"systemd-mount", "systemctl"} {
		l.must(fmt.Sprintf(`sudo sh -ec '
  mkdir -p /opt/test-bin /run/systemd/system/knurlos-open.service.d
  printf "[Service]\nBindReadOnlyPaths=/opt/test-bin/%[1]s:/usr/bin/%[1]s\n" >/run/systemd/system/knurlos-open.service.d/test.conf
  printf "#!/bin/sh\\ntouch /run/paused\\nexec sleep 60\\n" >/opt/test-bin/%[1]s
  chmod +x /opt/test-bin/%[1]s
  systemctl daemon-reload; systemctl show knurlos-open.service -p BindReadOnlyPaths | grep -q test-bin'`, boundary))
		l.request(l.waitOpen("closed"), diskKey, "passphrase")
		l.must("for i in $(seq 1 200); do test -e /run/paused && exit 0; sleep .05; done; exit 1")
		// Crash the opener first. Stopping the entire unit can terminate the
		// child first and start a normal rollback before the opener exits.
		l.must("sudo systemctl kill --kill-whom=main --signal=KILL knurlos-open.service")
		l.must("sudo systemctl stop knurlos-open.service && sudo rm /run/systemd/system/knurlos-open.service.d/test.conf && sudo systemctl daemon-reload")
		p := l.waitOpen("resume")
		if p.Operation.Problem != "interrupted" || p.Mounted != (boundary == "systemctl") || l.dataTargetActive() {
			t.Fatal("unsafe intermediate state", p)
		}
		l.phone.want("POST", "/api/unlock", map[string]string{"revision": p.Revision, "kind": "resume"}, 202, `"id"`)
		l.verify()
		if boundary == "systemd-mount" {
			l.PowerCut()
			l.Start()
		}
	}
}
