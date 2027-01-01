package vm

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"
)

// The assertions below read the guest independently. They do not import the
// code under test or derive a device path from the answer of the panel.
const (
	guardDevice = "/dev/disk/by-id/nvme-QEMU_NVMe_Ctrl_GUARD"
	room        = "/srv/knurl"
	storageAPI  = "/api/storage"
)

type fields = map[string]any

type storageDisk struct {
	Number                                     int
	ID, Label, State, Reason, Format, Physical string
	Partition                                  int
	Size                                       uint64
}
type storageReceipt struct {
	ID, Action, Step, Phase, Problem string
	Member, Progress                 int
}
type inventory struct {
	Revision, BootID string
	Disks            []storageDisk
	Job              *storageReceipt
	Summary          struct {
		Care struct {
			State, Problem, File, Self, Recovery string
			Repaired                             uint64
		}
		Free, Used                  uint64
		Copies                      int
		Verified, CanRestore, Paper bool
		LastCheck, LastManualCheck  time.Time
		RestoreOwner                string
	}
}
type review struct {
	ID     string
	Intent struct {
		Action, Source string
		Copies         int
		IDs, Folders   []string
	}
	Disks   []storageDisk
	Expires time.Time
}
type folders struct {
	Restore *struct {
		Owner string
		At    time.Time
	}
	Format             string
	Folders            []struct{ ID, Name string }
	Features, Warnings []string
}
type storageLab struct {
	*VM
	owner *browser
	guard string
}

func serial(i int) string { return fmt.Sprintf("GUEST%04d", i) }
func device(i int) string { return atDisk + serial(i) }

func storageGuest(t *testing.T, count int, sizes ...int64) *storageLab {
	t.Helper()
	return storageGuestAs(t, "alex", count, sizes...)
}
func storageGuestAs(t *testing.T, name string, count int, sizes ...int64) *storageLab {
	t.Helper()
	var disks []disk
	for i := 1; i <= count; i++ {
		var size int64 = 2 << 30
		if i <= len(sizes) {
			size = sizes[i-1]
		}
		disks = append(disks, disk{"sata", size, serial(i)})
	}
	v := server(t, append(disks, disk{"nvme", 128 << 20, "GUARD"})...)
	l := &storageLab{VM: v, owner: v.browser(t, 443)}
	l.owner.http.Timeout = time.Minute
	l.Packages(slices.Concat(raidPackages, lockPackages, []string{"acl", "xfsprogs", "libinih1", "libicu76"})...)
	l.shell(`echo update_initramfs=no >/etc/initramfs-tools/update-initramfs.conf
DEBIAN_FRONTEND=noninteractive apt-get install -y --no-install-recommends btrfs-progs mdadm cryptsetup-bin acl xfsprogs >/dev/null
for tool in mkfs.xfs xfs_repair getfacl setfacl mdadm cryptsetup mkfs.btrfs; do command -v "$tool"; done
mkdir /mnt/fixture
mkfs.ext4 -q -E lazy_itable_init=0,lazy_journal_init=0 ` + guardDevice + `
mount ` + guardDevice + ` /mnt/fixture
echo unrelated >/mnt/fixture/untouched
umount /mnt/fixture
sync`)
	l.guard = l.hash(guardDevice)
	t.Cleanup(func() {
		if l.power != nil {
			l.unchanged(l.guard, guardDevice)
		}
	})
	out := l.must("sudo apt-get install -y ./knurlos.deb 2>&1")
	l.owner.want("POST", "/api/setup", map[string]string{"code": find(t, setupCode, out), "name": name, "password": password}, 201, name)
	commit, err := exec.Command("git", "rev-parse", "--short", "HEAD").Output()
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("%s %s %s\n%s", strings.TrimSpace(string(commit)), v.arch, os.Getenv("DEB"), v.must("sha256sum knurlos.deb; dpkg-query -W acl xfsprogs cryptsetup-bin btrfs-progs mdadm e2fsprogs knurlos; lsblk -o KNAME,SERIAL,SIZE,FSTYPE,UUID; sync"))
	return l
}

// Pipe fixture secrets to the guest. Never put one in the SSH command line.
func (s *storageLab) pipe(input, script string) string {
	s.t.Helper()
	c := s.ssh("sudo bash -euo pipefail -c '" + strings.ReplaceAll(script, "'", `'\''`) + "'")
	c.Stdin = strings.NewReader(input)
	out, err := c.CombinedOutput()
	if err != nil {
		s.t.Fatalf("guest fixture %v: %s\n%s", err, script, out)
	}
	return string(out)
}
func (s *storageLab) shell(script string) string { s.t.Helper(); return s.pipe("", script) }
func (s *storageLab) hash(devices ...string) string {
	s.t.Helper()
	if len(devices) == 0 {
		s.t.Fatal("no disk to check")
	}
	return s.shell("sha256sum " + strings.Join(devices, " "))
}
func (s *storageLab) unchanged(before string, devices ...string) {
	s.t.Helper()
	if after := s.hash(devices...); before != after {
		s.t.Fatalf("disk contents changed\n%s\n%s", before, after)
	}
}

func (s *storageLab) api(client *browser, path string, body fields, result any, want ...int) int {
	s.t.Helper()
	method := "GET"
	var input io.Reader
	if body != nil {
		method = "POST"
		data, err := json.Marshal(body)
		if err != nil {
			s.t.Fatal(err)
		}
		input = bytes.NewReader(data)
	}
	req, err := http.NewRequest(method, client.base+storageAPI+path, input)
	if err != nil {
		s.t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", client.base)
	resp, err := client.http.Do(req)
	if err != nil {
		s.t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		s.t.Fatal(err)
	}
	var fault struct{ Error string }
	json.Unmarshal(raw, &fault)
	if !slices.Contains(want, resp.StatusCode) {
		s.t.Fatalf("%s %s returned %d (%s), want %v", method, storageAPI+path, resp.StatusCode, fault.Error, want)
	}
	if resp.Header.Get("Cache-Control") != "no-store" || bytes.Contains(raw, []byte("/dev/")) || bytes.Contains(raw, []byte(diskKey)) {
		s.t.Fatalf("unsafe response for %s", path)
	}
	if result != nil && json.Unmarshal(raw, result) != nil {
		s.t.Fatalf("invalid response for %s", path)
	}
	return resp.StatusCode
}
func (s *storageLab) scan() (inv inventory) {
	s.t.Helper()
	s.api(s.owner, "", nil, &inv, 200)
	if inv.Revision == "" || inv.BootID == "" || len(inv.Disks) == 0 {
		s.t.Fatal("incomplete inventory")
	}
	return
}
func (s *storageLab) member(inv inventory, n int) storageDisk {
	s.t.Helper()
	var chosen storageDisk
	for _, d := range inv.Disks {
		if d.Partition != 0 || d.Label != serial(n) && d.Label != serial(n)[5:] {
			continue
		}
		if d.ID == "" || d.Physical == "" || chosen.ID != "" {
			s.t.Fatalf("ambiguous disk %s in %+v", serial(n), inv.Disks)
		}
		chosen = d
	}
	if chosen.ID == "" {
		s.t.Fatalf("missing %s in %+v", serial(n), inv.Disks)
	}
	for _, d := range inv.Disks {
		if d.ID == chosen.ID && (d.Physical != chosen.Physical || d.Partition != 0 || d.Label != chosen.Label) {
			s.t.Fatal("duplicate disk identity", chosen.ID)
		}
	}
	return chosen
}
func (s *storageLab) request(action string, members ...int) fields {
	s.t.Helper()
	inv := s.scan()
	ids := []string{}
	for _, n := range members {
		ids = append(ids, s.member(inv, n).ID)
	}
	return fields{"action": action, "revision": inv.Revision, "ids": ids}
}
func (s *storageLab) preview(secret string, members ...int) (p folders) {
	s.t.Helper()
	req := s.request("preview", members...)
	delete(req, "action")
	if secret != "" {
		req["secret"] = secret
	}
	s.api(s.owner, "/preview", req, &p, 200)
	if p.Format == "" {
		s.t.Fatal("preview has no format")
	}
	return
}
func (s *storageLab) plan(req fields) (p review) {
	s.t.Helper()
	s.api(s.owner, "/plan", req, &p, 200)
	source, _ := req["source"].(string)
	ids := req["ids"].([]string)
	if p.ID == "" || p.Expires.IsZero() || !slices.Equal(p.Intent.IDs, ids) || len(p.Disks) != len(ids) || p.Intent.Action != req["action"] || p.Intent.Source != source {
		s.t.Fatal("incomplete or wrong review")
	}
	for i, d := range p.Disks {
		if d.ID != ids[i] || d.ID == source || slices.Contains(ids[:i], d.ID) {
			s.t.Fatal("wrong or repeated destination")
		}
	}
	return
}
func (s *storageLab) authorize(p review) fields {
	s.t.Helper()
	var auth struct{ Token string }
	s.api(s.owner, "/authorize", fields{"id": p.ID, "password": password}, &auth, 200)
	if auth.Token == "" {
		s.t.Fatal("empty approval")
	}
	return fields{"id": p.ID, "token": auth.Token}
}
func (s *storageLab) paper(p review) string {
	s.t.Helper()
	var key struct {
		Groups []string
		Index  int
	}
	s.api(s.owner, "/paper", fields{"id": p.ID}, &key, 200)
	if key.Index < 1 || key.Index > 8 || len(key.Groups) != 8 {
		s.t.Fatal("incomplete challenge")
	}
	for _, group := range key.Groups {
		if !regexp.MustCompile(`^[0-9]{6}$`).MatchString(group) {
			s.t.Fatal("invalid group")
		}
	}
	s.api(s.owner, "/paper/check", fields{"id": p.ID, "group": key.Groups[key.Index-1]}, nil, 200)
	return strings.Join(key.Groups, "")
}
func (s *storageLab) submit(body fields) storageReceipt {
	s.t.Helper()
	var r storageReceipt
	s.api(s.owner, "/confirm", body, &r, 202)
	if r.ID == "" {
		s.t.Fatal("no job ID")
	}
	return r
}
func (s *storageLab) receipt(id string) (r storageReceipt) {
	s.t.Helper()
	s.api(s.owner, "/jobs/"+id, nil, &r, 200)
	if r.ID != id || r.Phase == "" {
		s.t.Fatalf("wrong receipt %+v", r)
	}
	return
}
func (s *storageLab) wait(r storageReceipt, phases ...string) storageReceipt {
	s.t.Helper()
	prev := ""
	for end := time.Now().Add(4 * time.Minute); time.Now().Before(end); time.Sleep(250 * time.Millisecond) {
		r = s.receipt(r.ID)
		if prev != r.Phase+"/"+r.Step {
			prev = r.Phase + "/" + r.Step
			s.t.Logf("job %s %+v", r.ID, r)
		}
		if slices.Contains(phases, r.Phase) {
			return r
		}
		if slices.Contains([]string{"paused", "failed", "needs_review", "complete"}, r.Phase) {
			break
		}
	}
	s.t.Fatalf("want %v, got %+v", phases, r)
	return r
}
func (s *storageLab) finish(body fields) storageReceipt {
	s.t.Helper()
	return s.wait(s.submit(body), "complete")
}

func (s *storageLab) caseOf(name string, run func(*testing.T)) {
	s.t.Run(name, func(t *testing.T) {
		whole := s.t
		s.t = t
		defer func() { s.t = whole }()
		run(t)
	})
}

// Paths, original rights (including POSIX ACLs), contents and link targets
// stay in the test runner, outside the VM that suffers the fault.
const manifest = `
python3 - <<'PY'
import os, stat, hashlib, json
def inspect(name):
    st = os.lstat(name)
    info = [name, st.st_uid, st.st_gid, st.st_mode, {
        x: os.getxattr(name,x,follow_symlinks=False).hex()
        for x in os.listxattr(name,follow_symlinks=False)}]
    if stat.S_ISREG(st.st_mode):
        with open(name,'rb') as f: info.extend([st.st_nlink, hashlib.file_digest(f,'sha256').hexdigest()])
    if stat.S_ISLNK(st.st_mode): info.append(os.readlink(name))
    print(json.dumps(info,sort_keys=True))
    if stat.S_ISDIR(st.st_mode):
        for child in sorted(os.listdir(name)): inspect(os.path.join(name,child))
for name in sorted(os.listdir('.')):
    if name != 'knurlos': inspect(name)
PY
`

const seed = `
mkdir -p Photos Private
printf 'confirmed sample\n' >Photos/sample
ln Photos/sample Photos/linked
ln -s ../Photos/sample Private/link
chown -R 1201:1202 Photos
chmod 0750 Photos
chmod 0700 Private
setfacl -m u:1203:r-x Photos
python3 -c "import os; os.setxattr('Photos/sample', 'user.private', b'attribute')"
sync -f .
`

type legacyVolume struct {
	numbers        []int
	devices        []string
	format, secret string
	open, close    string
	manifest       string
}

func (s *storageLab) existing(kind, extra string) legacyVolume {
	s.t.Helper()
	v := legacyVolume{numbers: []int{1}, devices: []string{device(1)}, format: kind}
	dev := device(1)
	switch kind {
	case "md":
		v.numbers = append(v.numbers, 2)
		v.devices = append(v.devices, device(2))
		v.format = "ext4"
		s.shell(`mkdir -p /etc/udev/rules.d
for f in /usr/lib/udev/rules.d/*md-raid-assembly.rules; do ln -s /dev/null /etc/udev/rules.d/$(basename "$f"); done
udevadm control --reload
mdadm --create /dev/md0 --run --assume-clean --level=1 --raid-devices=2 --metadata=1.2 ` + strings.Join(v.devices, " "))
		v.open = "mdadm --assemble --readonly /dev/md0 " + strings.Join(v.devices, " ") + "\n"
		v.close = "mdadm --stop /dev/md0\n"
		dev = "/dev/md0"
	case "luks":
		v.format = "btrfs"
		v.secret = diskKey
		v.open = "cryptsetup open --key-file=- " + dev + " legacy\n"
		v.close = "cryptsetup close legacy\n"
		s.pipe(v.secret, "cryptsetup luksFormat -q --type luks2 --pbkdf=pbkdf2 --pbkdf-force-iterations=1000 "+dev+" -")
		s.pipe(v.secret, v.open)
		dev = "/dev/mapper/legacy"
	}
	s.shell("mkfs." + v.format + " -q " + dev + "\nmount " + dev + " /mnt/fixture\ncd /mnt/fixture\n" + seed + extra)
	v.manifest = s.shell("cd /mnt/fixture\n" + manifest)
	if !strings.Contains(v.manifest, "Photos/sample") || !strings.Contains(v.manifest, "system.posix_acl_access") {
		s.t.Fatal("missing reference data")
	}
	s.shell("umount /mnt/fixture\n" + v.close + "udevadm trigger --action=change --subsystem-match=block; udevadm settle; sync")
	v.open += "mount -o ro," + map[string]string{"ext4": "noload", "xfs": "norecovery", "btrfs": "nologreplay"}[v.format] + " " + dev + " /mnt/fixture\n"
	return v
}
func (s *storageLab) checkLegacy(v legacyVolume, added bool) {
	s.t.Helper()
	check := "test ! -e knurlos"
	if added {
		check = "test -d knurlos && test ! -L knurlos"
	}
	s.pipe(v.secret, v.open)
	got := s.shell("cd /mnt/fixture\n" + check + "\n" + manifest)
	if got != v.manifest {
		s.t.Fatalf("original files or rights changed\n%s\n%s", v.manifest, got)
	}
	s.shell("umount /mnt/fixture\n" + v.close)
}

func rangeOf(n int) []int {
	a := make([]int, n)
	for i := range a {
		a[i] = i + 1
	}
	return a
}

func (s *storageLab) inspectBlank(members ...int) {
	s.t.Helper()
	for _, i := range members {
		d := s.member(s.scan(), i)
		if d.State == "unknown" && d.Reason == "inspect" {
			if p := s.preview("", i); p.Format != "blank" {
				s.t.Fatalf("unexpected contents of %s", serial(i))
			}
			d = s.member(s.scan(), i)
		}
		if d.State != "blank" {
			s.t.Fatalf("not a blank candidate %+v", d)
		}
	}
}

func (s *storageLab) ready(req fields) (fields, string) {
	s.t.Helper()
	p := s.plan(req)
	var key string
	switch req["action"] {
	case "create", "recovery", "migrate":
		key = s.paper(p)
	}
	body := s.authorize(p)
	body["secret"] = diskKey
	body["slide"] = true
	return body, key
}
func (s *storageLab) createBody(n, copies int) (fields, string) {
	s.t.Helper()
	s.inspectBlank(rangeOf(n)...)
	req := s.request("create", rangeOf(n)...)
	req["copies"] = copies
	return s.ready(req)
}
func (s *storageLab) create(n, copies int) string {
	s.t.Helper()
	body, key := s.createBody(n, copies)
	s.finish(body)
	s.profiles(n, copies)
	return key
}

// Read the allocations rather than the requested profiles. Even a single
// leftover block group in a weaker profile fails this check.
func (s *storageLab) profiles(n, copies int) {
	s.t.Helper()
	actual := s.shell(`test "$(findmnt -n -M /srv/knurl -o FSTYPE)" = btrfs
findmnt -n -M /srv/knurl -o OPTIONS | grep -qw rw
systemctl is-active --quiet knurlos-data.target
btrfs filesystem df -b /srv/knurl`)
	want := map[string]string{"Data": "single", "Metadata": "RAID1", "System": "RAID1"}
	if copies == 2 {
		want["Data"] = "RAID1"
	}
	if copies == 3 {
		for kind := range want {
			want[kind] = "RAID1C3"
		}
	}
	if n == 1 {
		want["Metadata"] = "DUP"
		want["System"] = "DUP"
	}
	for _, row := range regexp.MustCompile(`(?m)^(Data|Metadata|System), ([^:]+):`).FindAllStringSubmatch(actual, -1) {
		if !strings.EqualFold(row[2], want[row[1]]) {
			s.t.Fatalf("wrong block group in %s", actual)
		}
		delete(want, row[1])
	}
	if len(want) != 0 {
		s.t.Fatalf("missing profiles in %s", actual)
	}
	s.t.Logf("%d disks, %d copies\n%s", n, copies, actual)
	s.shell(fmt.Sprintf(`test "$(btrfs filesystem show --raw /srv/knurl | grep -c 'devid ')" -eq %d
findmnt -n -M /srv/knurl -o OPTIONS | grep -qw noatime`, n))
	summary := s.scan().Summary
	if !summary.Verified || summary.Copies != copies {
		s.t.Fatalf("panel and disk profiles differ %+v", summary)
	}
}
func (s *storageLab) keyWorks(key string, i int) bool {
	s.t.Helper()
	c := s.ssh("sudo cryptsetup open --test-passphrase --key-file=- " + device(i))
	c.Stdin = strings.NewReader(key)
	out, err := c.CombinedOutput()
	if err == nil {
		return true
	}
	if status, ok := err.(*exec.ExitError); ok && status.ExitCode() == 2 {
		return false
	}
	s.t.Fatalf("cannot verify %s: %v %s", serial(i), err, out)
	return false
}
func (s *storageLab) openAs(kind, key string) {
	s.t.Helper()
	u := &lab{VM: s.VM, phone: s.owner}
	u.request(u.waitOpen("closed"), key, kind)
	u.waitOpen("open")
	if !u.dataTargetActive() || !u.mountVerified() || u.readOnly() {
		s.t.Fatal("unexpected service or mount state")
	}
}
func (s *storageLab) writeSample() string {
	s.t.Helper()
	return s.shell("cd " + room + "\nmkdir -p sample; cd sample\n" + seed + manifest)
}
func (s *storageLab) checkSample(want string) {
	s.t.Helper()
	if got := s.shell("cd " + room + "/sample\n" + manifest); got != want || want == "" {
		s.t.Fatalf("changed data\n%s\n%s", want, got)
	}
}

// Check the sysfs counters on one boot. These also detect writes that restore
// the old bytes. Use whole-device hashes for previews and across power cuts.
func (s *storageLab) writes(devices ...string) string {
	s.t.Helper()
	return s.shell("for dev in " + strings.Join(devices, " ") + `; do
d=/sys/class/block/$(basename "$(readlink -f "$dev")")
test -b "$dev"
echo "$dev $(cat "$d/dev") $(cat "$d/diskseq") $(awk '{print $7,$14}' "$d/stat")"
done`)
}
func (s *storageLab) noWrites(before string, devices ...string) {
	s.t.Helper()
	if after := s.writes(devices...); before != after || before == "" {
		s.t.Fatalf("unexpected disk writes or replacement\n%s\n%s", before, after)
	}
}

func (s *storageLab) probeFacts(device string) string {
	s.t.Helper()
	return s.shell("dev=" + device + `
d=/sys/class/block/$(basename "$(readlink -f "$dev")")
cat "$d/stat"
grep -E 'ID_(FS|SERIAL|PART)' "/run/udev/data/b$(cat "$d/dev")" || true
wipefs --no-act --noheadings --output TYPE "$dev"
blkid -p -o export "$dev" || echo "blkid exit $?"`)
}

// Resolve KnurlOS member numbers from independently checked LUKS UUIDs.
// Never use a name from the web response for raw access.
func (s *storageLab) mapping(i int) string {
	s.t.Helper()
	var cfg struct {
		Members []struct {
			Serial, UUID string
			Number       int
		}
	}
	if json.Unmarshal([]byte(s.shell("cat /etc/knurlos/disks.json")), &cfg) != nil {
		s.t.Fatal("invalid registration")
	}
	uuid := strings.TrimSpace(s.shell("cryptsetup luksUUID " + device(i)))
	for _, m := range cfg.Members {
		if m.Serial == serial(i) && m.UUID == uuid && m.Number > 0 {
			name := fmt.Sprintf("knurl-%d", m.Number)
			s.shell("test \"$(readlink -f " + device(i) + ")\" = \"/dev/$(ls /sys/class/block/$(basename $(readlink -f /dev/mapper/" + name + "))/slaves)\"")
			return "/dev/mapper/" + name
		}
	}
	s.t.Fatalf("no verified mapping for member %d", i)
	return ""
}

func (s *storageLab) diagnoseMirror() {
	if !s.t.Failed() {
		return
	}
	s.t.Log("independent read-only array diagnostic", s.shell(`
cat /proc/mdstat
if grep -q '^md[0-9]' /proc/mdstat; then exit 0; fi
exec 3<`+device(1)+` 4<`+device(2)+`
mdadm --examine /proc/self/fd/3
mdadm --examine /proc/self/fd/4
if mdadm --assemble --config=none --readonly /dev/md/kntest /proc/self/fd/3 /proc/self/fd/4; then
  cat /proc/mdstat
  ls -l /dev/md/
  cat /sys/block/md*/md/{uuid,level,array_state} || true
  mdadm --stop /dev/md/kntest
fi`))
}

// Freeze one real installation per family of destructive faults. QEMU opens
// these backing files read-only. Each child gets its own system disk, data
// disks, unrelated guard and guest boot ID. No child writes to another child.
type faultFixture struct {
	base                        *storageLab
	paper, files, headers, boot string
	n                           int
}

func freezeStorage(t *testing.T, n int) faultFixture {
	t.Helper()
	start := time.Now()
	s := storageGuest(t, n)
	key := s.create(n, n)
	files := s.writeSample()
	boot := s.scan().BootID
	s.shell("sync")
	headers := s.headerHashes()
	s.unchanged(s.guard, guardDevice)
	s.PowerCut()
	t.Logf("prepared %d-member reference in %s", n, time.Since(start))
	return faultFixture{s, key, files, headers, boot, n}
}

func (f faultFixture) guest(t *testing.T) *storageLab {
	t.Helper()
	start := time.Now()
	base := f.base
	if base.power != nil {
		t.Fatal("reference VM must be off")
	}
	dir, err := os.MkdirTemp("/tmp", "knurlos-vm")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	v := &VM{t: t, arch: base.arch, dir: dir, overlays: true, disks: slices.Clone(base.disks), ports: base.ports}
	t.Cleanup(v.stop)
	t.Cleanup(v.explain)
	for _, name := range []string{"cidata", "key"} {
		if err := os.Symlink(base.file(name), v.file(name)); err != nil {
			t.Fatal(err)
		}
	}
	overlay := func(name, format string) {
		v.tool("qemu-img", "create", "-q", "-f", "qcow2", "-F", format, "-b", base.file(name), v.file(name))
	}
	overlay("disk.qcow2", "qcow2")
	for _, d := range v.disks {
		overlay(d.serial+".img", "raw")
	}
	v.Start()
	s := &storageLab{VM: v, guard: base.guard, owner: v.browser(t, 443)}
	s.owner.http.Jar = base.owner.http.Jar
	s.owner.http.Timeout = time.Minute
	t.Cleanup(func() {
		if s.power != nil {
			s.unchanged(s.guard, guardDevice)
		}
	})
	if s.scan().BootID == f.boot || s.headerEvidence() != f.headers {
		t.Fatal("incorrect starting state")
	}
	s.openAs("passphrase", diskKey)
	s.profiles(f.n, f.n)
	s.checkSample(f.files)
	for _, i := range rangeOf(f.n) {
		s.mapping(i)
	}
	t.Logf("verified private guest in %s", time.Since(start))
	return s
}

// Use the exact backup size for registered members. Before registration,
// sample the first 16 MiB and require zero written sectors since startup.
// Never include a live Btrfs superblock in a key-header comparison.
func (s *storageLab) headerHashes() string {
	s.t.Helper()
	return s.shell(`for dev in /dev/disk/by-id/ata-QEMU_HARDDISK_GUEST*; do
 length=16777216
 if test -s /etc/knurlos/disks.json; then
   length=$(stat -c %s "/var/lib/knurlos-storage/headers/$(cryptsetup luksUUID "$dev").header")
   test "$length" -gt 0
 fi
 head -c "$length" "$dev" | sha256sum
done`)
}
