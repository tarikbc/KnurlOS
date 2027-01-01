package vm

import (
	"strings"
	"testing"
	"time"
)

// The network receiver and SMART response are local fixtures. The actual
// systemd units, kernel events, panel, helper and database run in Debian.
// No browser is open.
func TestAlertEvents(t *testing.T) {
	t.Parallel()
	v := server(t, disk{"sata", 512 << 20, "SAMPLE"})
	v.must("sudo apt-get install -y ./knurlos.deb >/dev/null && sudo systemctl stop knurlos-panel knurlos-gate")
	v.must("sudo install -d -m 0750 -o knurlos-gate -g knurlos-gate /run/knurlos-gate && sudo mkdir -p /var/lib/knurlos-jobs")
	// A repeatable SMART fault. The simulated device refuses a question
	// without the same standby protection as a real disk.
	v.must(`sudo mkdir -p /var/lib/smartmontools /usr/local/lib/knurlos-test /etc/systemd/system/knurlos-helper.service.d
 sudo tee /usr/local/lib/knurlos-test/smartctl >/dev/null <<'PY'
#!/usr/bin/python3 -B
import json, os, sys
assert "--nocheck=standby,3" in sys.argv
fault = os.path.samefile(sys.argv[-1], "/dev/disk/by-id/ata-QEMU_HARDDISK_SAMPLE") and not os.path.exists("/run/good")
print(json.dumps({"smart_status":{"passed":not fault}}))
PY
 sudo chmod 0755 /usr/local/lib/knurlos-test/smartctl
 printf '[Service]\nEnvironment=PATH=/usr/local/lib/knurlos-test:/usr/sbin:/usr/bin:/sbin:/bin\n' | sudo tee /etc/systemd/system/knurlos-helper.service.d/sim.conf >/dev/null
 sudo systemctl daemon-reload`)
	cmd := v.ssh("sudo tee /run/receiver.py >/dev/null")
	cmd.Stdin = strings.NewReader(`
import http.server, json, os, socketserver
os.chdir("/run/knurlos-gate")
os.umask(0o007)
class Receiver(http.server.BaseHTTPRequestHandler):
 def log_message(self,*args): pass
 def send_json(self, data):
  self.send_response(200); self.end_headers(); self.wfile.write(json.dumps(data).encode())
 def do_GET(self):
  self.send_json(True if self.path == "/alerts/enabled" else {})
 def do_POST(self):
  assert self.path == "/alerts/deliver"
  c=json.loads(self.rfile.read(int(self.headers["Content-Length"])))
  assert set(c)=={"id","at","transition","severity","key","destination"}
  assert "personal" not in str(c) and "SAMPLE" not in str(c)
  with open("transitions","a") as log: print(c["key"],c["transition"],file=log)
  self.send_json(None)
socketserver.UnixStreamServer("control.sock", Receiver).serve_forever()
`)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatal(err, string(out))
	}
	v.must(`sudo systemd-run --quiet --unit=receiver -p User=knurlos-gate python3 -B /run/receiver.py
 for i in $(seq 1 100);do sudo test -S /run/knurlos-gate/control.sock && break; sleep .05;done
 sudo test -S /run/knurlos-gate/control.sock && sudo systemctl start knurlos-panel`)
	report := func(pass string) {
		t.Helper()
		v.must(`printf '{"name":"personal","end":"%s","ok":%s,"every":"1d"}\n' "$(date -u +%FT%TZ)" ` + pass + ` | sudo tee /var/lib/knurlos-jobs/copy.json >/dev/null`)
	}
	wait := func(text string, n int) {
		t.Helper()
		var got string
		for end := time.Now().Add(12 * time.Second); time.Now().Before(end); time.Sleep(300 * time.Millisecond) {
			got = v.must("sudo cat /run/knurlos-gate/transitions 2>/dev/null || true")
			if strings.Count(got, text) == n {
				return
			}
		}
		t.Fatalf("expected %d instances of %q, got %q\n%s", n, text, got, v.must("sudo journalctl --no-pager -q -n 15 -u receiver -u knurlos-panel -u knurlos-helper"))
	}
	report("false")
	wait("job.failed open", 1)
	v.must("sudo systemctl restart knurlos-panel")
	time.Sleep(2 * time.Second)
	report("true")
	wait("job.failed resolved", 1)
	// A poll of mountinfo consumes its change marker. There must be exactly
	// one epoll registration for the persistent mountinfo descriptor.
	v.must(`sudo python3 -B - "$(systemctl show -P MainPID knurlos-panel)" <<'PYTHON'
import os, pathlib, re, sys
proc = pathlib.Path("/proc") / sys.argv[1]
watchers = {}
for fd in (proc / "fd").iterdir():
    try:
        dest = os.readlink(fd)
        if dest.endswith("/mountinfo"):
            watchers[int(fd.name)] = 0
    except FileNotFoundError:
        pass
for info in (proc / "fdinfo").iterdir():
    try:
        for n in re.findall(r"^tfd:\s+(\d+) ", info.read_text(), re.MULTILINE):
            if int(n) in watchers:
                watchers[int(n)] += 1
    except FileNotFoundError:
        pass
assert list(watchers.values()) == [1], watchers
PYTHON`)
	// Now the failure comes from a real service with a timer.
	v.must(`printf '[Service]\nType=oneshot\nExecStart=/usr/bin/test -e /run/pass\n' | sudo tee /etc/systemd/system/personal.service >/dev/null
 printf '[Timer]\nOnActiveSec=1d\n' | sudo tee /etc/systemd/system/personal.timer >/dev/null
 sudo systemctl daemon-reload && sudo systemctl start personal.timer`)
	time.Sleep(2 * time.Second)
	v.must("! sudo systemctl start personal.service")
	wait("job.failed open", 2)
	v.must("sudo touch /run/pass && sudo systemctl start personal.service")
	wait("job.failed resolved", 2)
	// The state file changes, so the panel may ask for new health evidence.
	v.must("sudo touch /var/lib/smartmontools/smartd.TEST.state")
	wait("disk.failing open", 1)
	v.must("sudo touch /run/good /var/lib/smartmontools/smartd.TEST.state")
	wait("disk.failing resolved", 1)
	// An existing disk fills offline, then the owner mounts it read-only.
	v.must(`sudo mkfs.ext4 -q ` + atDisk + `SAMPLE && sudo mkdir -p /mnt/media && sudo udevadm settle &&
 sudo mount ` + atDisk + `SAMPLE /mnt/media && sudo fallocate -l 435M /mnt/media/data && sudo umount /mnt/media &&
 sudo mount -o ro ` + atDisk + `SAMPLE /mnt/media`)
	wait("storage.readonly open", 1)
	wait("storage.full open", 1)
	v.must(`sudo umount /mnt/media && sudo mount ` + atDisk + `SAMPLE /mnt/media && sudo truncate -s0 /mnt/media/data`)
	wait("storage.readonly resolved", 1)
	wait("storage.full resolved", 1)
	// Exercise repeated changes after udev settled, without a browser or
	// any other event to mask a missed transition.
	for n := 2; n <= 4; n++ {
		v.must("sudo umount /mnt/media && sudo mount -o ro " + atDisk + "SAMPLE /mnt/media")
		wait("storage.readonly open", n)
		v.must("sudo umount /mnt/media && sudo mount " + atDisk + "SAMPLE /mnt/media")
		wait("storage.readonly resolved", n)
	}
	v.must("sudo umount /mnt/media")
	// Remember the disk once, then unplug it with all pages closed.
	v.must("sudo knurlos status >/dev/null")
	v.must(`echo 1 | sudo tee /sys/block/$(basename $(readlink -f ` + atDisk + `SAMPLE))/device/delete >/dev/null`)
	wait("disk.gone open", 1)
}
