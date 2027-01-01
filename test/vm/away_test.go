package vm

import (
	"fmt"
	"slices"
	"strings"
	"testing"
)

// The second browser has only the private route, no home interface or default route.
// The synthetic passphrase travels on stdin, never in process arguments.
func (l *lab) away(degraded bool) {
	l.must(`sudo sh -ec '
  ip netns add remote
  ip link add lab0 type veth peer name lab1
  ip link set lab1 netns remote
  ip addr add 100.88.0.1/30 dev lab0
  ip link set lab0 up
  ip -n remote addr add 100.88.0.2/30 dev lab1
  ip -n remote link set lab1 up
  ! ip -n remote route get 10.0.2.15 2>/dev/null'
 `)
	cmd := l.ssh(fmt.Sprintf(`sudo ip netns exec remote python3 -B -c '
import http.cookiejar,json,ssl,sys,urllib.request as u
client=u.build_opener(u.HTTPSHandler(context=ssl._create_unverified_context()),u.HTTPCookieProcessor(http.cookiejar.CookieJar()))
def call(path,body=None):
 data=json.dumps(body).encode() if body is not None else None
 with client.open(u.Request("https://100.88.0.1/api/"+path,data=data,headers={"Content-Type":"application/json"}),timeout=12) as res:
  return json.load(res)
creds=json.load(sys.stdin)
call("signin",dict(name="alex",password=creds["password"]))
p=call("unlock")
assert p["state"] in ("closed","missing")
op=call("unlock",dict(revision=p["revision"],kind="passphrase",secret=creds["secret"],degraded=%s))
assert op["id"]
'`, map[bool]string{true: "True", false: "False"}[degraded]))
	cmd.Stdin = strings.NewReader(fmt.Sprintf(`{"password":%q,"secret":%q}`, password, diskKey))
	if out, err := cmd.CombinedOutput(); err != nil {
		l.t.Fatal("private browser", err, string(out))
	}
}

func TestUnlockAway(t *testing.T) {
	l := unlockLab(t, 2)
	l.away(false)
	l.verify()
	l.must("sync")
	l.PowerCut()
	l.Start()
	old := l.waitOpen("closed")
	l.must("echo 1 | sudo tee /sys/block/$(basename $(readlink -f " + atDisk + "LOCK2))/device/delete; sudo udevadm settle")
	p := l.waitOpen("missing")
	if p.Missing != 1 || !p.Degraded || old.Revision == p.Revision {
		t.Fatal("one member", p)
	}
	l.phone.want("POST", "/api/unlock", map[string]string{"revision": p.Revision, "kind": "passphrase", "secret": diskKey}, 409, "stale")
	if l.mountVerified() || l.dataTargetActive() {
		t.Fatal("opened without confirmation")
	}
	l.away(true)
	p = l.waitOpen("partial")
	if !p.ReadOnly || !l.readOnly() || l.dataTargetActive() || !slices.Equal(l.before, l.fileChecksums()) {
		t.Fatal("unsafe degraded mount", p)
	}
	if _, err := l.Run("sudo touch /srv/knurl/unexpected"); err == nil {
		t.Fatal("degraded mount is writable")
	}
}

func TestUnlockWrongDisk(t *testing.T) {
	l := unlockLab(t, 2)
	p := l.waitOpen("closed")
	l.must(`sudo sed -i s/LOCK2/OTHER/g /etc/knurlos/disks.json`)
	if now := l.statusOpen(); now.State != "unknown" {
		t.Fatal("changed serial accepted", now)
	}
	l.phone.want("POST", "/api/unlock", map[string]string{"revision": p.Revision, "kind": "passphrase", "secret": diskKey}, 503, "helper_down")
	l.must(`sudo sed -i s/OTHER/LOCK2/g /etc/knurlos/disks.json
 sudo systemctl restart knurlos-helper.service`)
	l.must(`sudo sed -i -E 's/"filesystem":"[^"]+"/"filesystem":"00000000-0000-0000-0000-000000000001"/' /etc/knurlos/disks.json`)
	p = l.waitOpen("closed")
	l.request(p, diskKey, "passphrase")
	l.waitOpen("stale")
	if l.dataTargetActive() || l.mountVerified() {
		t.Fatal("mounted another filesystem with the same label")
	}
}
