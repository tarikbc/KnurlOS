package vm

import (
	"bytes"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"os"
	"regexp"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"
)

const password = "correct horse"

var (
	setupCode = regexp.MustCompile(`Setup code: +([A-Z0-9]{3}-[A-Z0-9]{3})\n`)
	resetCode = regexp.MustCompile(`Code: ([A-Z0-9]{3}-[A-Z0-9]{3})\n`)
	address   = regexp.MustCompile(`phone or computer: +(https://[0-9.]+(:[0-9]+)?)\n`)
)

// server starts a machine with the packages in it, but not installed.
func server(t *testing.T, disks ...disk) *VM {
	t.Helper()
	arch := os.Getenv("ARCH")
	if arch == "" {
		arch = runtime.GOARCH
	}
	v := Start(t, arch)
	for _, d := range disks {
		v.Disk(d)
	}
	v.Start()
	for name, variable := range map[string]string{"knurlos.deb": "DEB", "newer.deb": "DEB_NEWER"} {
		path := os.Getenv(variable)
		if path == "" {
			t.Fatalf(`no %s: use "make vm"`, variable)
		}
		if err := v.Copy(path, name); err != nil {
			t.Fatal(err)
		}
	}
	v.Packages("smartmontools") // the package asks for it
	// Debian made its own files a moment ago. On a real server they are old and
	// safe. From here on, a power cut finds what we did not write to the disk.
	v.must("sync")
	return v
}

// must runs a command that has to work.
func (v *VM) must(command string) string {
	v.t.Helper()
	out, err := v.Run(command)
	if err != nil {
		v.t.Fatalf("%s: %v\n%s", command, err, out)
	}
	return out
}

func find(t *testing.T, form *regexp.Regexp, text string) string {
	t.Helper()
	m := form.FindStringSubmatch(text)
	if m == nil {
		t.Fatalf("no %s in:\n%s", form, text)
	}
	return m[1]
}

// browser is one phone or computer, with its own session.
type browser struct {
	t    *testing.T
	base string
	http *http.Client
	cert []byte // of the last answer
}

func (v *VM) browser(t *testing.T, port int) *browser {
	jar, _ := cookiejar.New(nil)
	return &browser{t: t, base: fmt.Sprintf("https://127.0.0.1:%d", v.Port(port)), http: &http.Client{
		Jar: jar, Timeout: 10 * time.Second,
		Transport: &http.Transport{DisableKeepAlives: true, TLSClientConfig: &tls.Config{InsecureSkipVerify: true}},
	}}
}

func (b *browser) call(method, path string, body map[string]string) (status int, text string, err error) {
	var in io.Reader
	if body != nil {
		j, _ := json.Marshal(body)
		in = bytes.NewReader(j)
	}
	r, err := http.NewRequest(method, b.base+path, in)
	if err != nil {
		return 0, "", err
	}
	a, err := b.http.Do(r)
	if err != nil {
		return 0, "", err
	}
	defer a.Body.Close()
	b.cert = a.TLS.PeerCertificates[0].Raw
	all, err := io.ReadAll(a.Body)
	return a.StatusCode, string(all), err
}

// want makes a request and checks the status and a part of the answer.
func (b *browser) want(method, path string, body map[string]string, status int, part string) {
	b.t.Helper()
	got, text, err := b.call(method, path, body)
	if err != nil || got != status || !strings.Contains(text, part) {
		b.t.Fatalf("%s %s: %d %v, want %d with %q in:\n%s", method, path, got, err, status, part, text)
	}
}

func (b *browser) wantPerson(name string) {
	b.t.Helper()
	b.want("GET", "/api/state", nil, 200, `"name":"`+name+`"`)
}

func (b *browser) wantStranger() {
	b.t.Helper()
	b.want("GET", "/api/state", nil, 200, `"person":null`)
}

type step struct {
	name string
	run  func(t *testing.T)
}

// steps runs one step after the other. Each one needs the one before it.
func (v *VM) steps(all []step) {
	whole := v.t
	defer func() { v.t = whole }()
	for _, s := range all {
		if !whole.Run(s.name, func(t *testing.T) { v.t = t; s.run(t) }) {
			whole.FailNow()
		}
	}
}

const listening = "ss -Hltn | awk '{print $4}' | sort -u"

func TestInstall(t *testing.T) {
	t.Parallel()
	v := server(t)
	phone := v.browser(t, 443)
	var code string
	var cert []byte
	before := v.must(listening)

	v.steps([]step{
		{"the install shows an address and a code", func(t *testing.T) {
			out := v.must("sudo apt-get install -y ./knurlos.deb 2>&1")
			code = find(t, setupCode, out)
			if a := find(t, address, out); a != "https://10.0.2.15" {
				t.Errorf("the address is %s", a)
			}
			if strings.Contains(strings.ToLower(out), "warning:") || strings.Contains(out, "Failed") {
				t.Errorf("the install complains:\n%s", out)
			}
		}},
		{"the address opens, and the code makes the owner", func(t *testing.T) {
			phone.want("GET", "/", nil, 200, "KnurlOS")
			cert = phone.cert
			phone.want("POST", "/api/setup", map[string]string{"code": code, "name": "João", "password": password}, 201, "João")
			v.PowerCut() // at once: nothing had time to go to the disk by itself
		}},
		{"the owner is there after a power cut", func(t *testing.T) {
			v.Start()
			phone.wantPerson("João")
			if !bytes.Equal(phone.cert, cert) {
				t.Error("the certificate is new, so each browser shows its warning again")
			}
			computer := v.browser(t, 443)
			computer.want("POST", "/api/signin", map[string]string{"name": "João", "password": password}, 200, "João")
			computer.wantPerson("João")
		}},
		{"only two ports are open, and nothing runs as root", func(t *testing.T) {
			more := ""
			for line := range strings.Lines(v.must(listening)) {
				if !strings.Contains(before, line) {
					more += line
				}
			}
			if more != "*:443\n*:80\n" {
				t.Errorf("new ports:\n%s", more)
			}
			if who := v.must("ps -C knurlos -o user:20= | sort"); who != "knurlos\nknurlos-gate\n" {
				t.Errorf("KnurlOS runs as:\n%s", who)
			}
		}},
		{"the gate cannot read the data of the panel", func(t *testing.T) {
			as := "sudo systemd-run -q --pipe --wait -p User=knurlos-gate -p SupplementaryGroups=knurlos "
			if out, err := v.Run(as + "ls /var/lib/knurlos"); err == nil || !strings.Contains(out, "Permission denied") {
				t.Errorf("the folder of the panel: %v\n%s", err, out)
			}
			open := as + `python3 -c 'import socket, sys; socket.socket(socket.AF_UNIX).connect("/run/knurlos/" + sys.argv[1])' `
			if out, err := v.Run(open + "control.sock"); err == nil || !strings.Contains(out, "PermissionError") {
				t.Errorf("the control socket: %v\n%s", err, out)
			}
			v.must(open + "panel.sock") // the way that it needs
		}},
		{"the panel sets the safe address, and cannot read the token again", func(t *testing.T) {
			as := "sudo systemd-run -q --pipe --wait -p User=knurlos -p SupplementaryGroups=knurlos-gate "
			if out, err := v.Run(as + "ls /var/lib/knurlos-gate"); err == nil || !strings.Contains(out, "Permission denied") {
				t.Errorf("the folder of the gate: %v\n%s", err, out)
			}
			if out, err := v.Run("curl -s --unix-socket /run/knurlos-gate/control.sock http://gate/address"); err == nil {
				t.Errorf("another user can ask the gate:\n%s", out)
			}
			phone.want("GET", "/api/address", nil, 200, `"private":false`)
			want := map[string]string{"domain": "nas.example.net", "token": "secret-4711", "reach": "home", "password": password}
			phone.want("POST", "/api/address", want, 204, "")
			state := func(part string) {
				t.Helper()
				for end := time.Now().Add(time.Minute); ; time.Sleep(time.Second) {
					_, text, err := phone.call("GET", "/api/address", nil)
					if strings.Contains(text, part) {
						return
					}
					if time.Now().After(end) {
						t.Fatalf("no %s: %v %s", part, err, text)
					}
				}
			}
			state(`"problem":"no_internet"`) // this machine has none
			if files := v.must("sudo stat -c '%n %a %U' /var/lib/knurlos-gate/setting.json"); files != "/var/lib/knurlos-gate/setting.json 600 knurlos-gate\n" {
				t.Errorf("the file with the token: %s", files)
			}
			v.must("sudo systemctl restart knurlos-gate")
			state(`"domain":"nas.example.net"`)
			if log := v.must("sudo journalctl -q --no-pager"); strings.Contains(log, "secret-4711") {
				t.Error("the token is in the log")
			}
			phone.want("POST", "/api/address/stop", map[string]string{"password": password}, 200, `"left":[]`)
			v.must("sudo test ! -e /var/lib/knurlos-gate/setting.json")
			phone.wantPerson("João")
		}},
		{"the panel comes back after a crash", func(t *testing.T) {
			killed := make(chan error, 1)
			go func() {
				_, err := v.Run("sudo pkill -KILL -u knurlos -x knurlos")
				killed <- err
			}()
			down := false
			for end := time.Now().Add(6 * time.Second); ; time.Sleep(20 * time.Millisecond) {
				status, text, err := phone.call("GET", "/", nil)
				if err != nil {
					t.Fatal("the gate must always answer: ", err)
				}
				if status == 502 && strings.Contains(text, "<h1>") {
					down = true
				} else if status == 200 && down {
					break
				}
				if time.Now().After(end) {
					t.Fatalf("down: %v, last answer: %d %s", down, status, text)
				}
			}
			if err := <-killed; err != nil {
				t.Fatal(err)
			}
			phone.wantPerson("João")
		}},
		{"a new password ends the old sessions", func(t *testing.T) {
			tablet := v.browser(t, 443)
			reset := find(t, resetCode, v.must("sudo knurlos code"))
			tablet.want("POST", "/api/reset", map[string]string{"code": reset, "password": "another horse"}, 200, "João")
			tablet.wantPerson("João")
			phone.wantStranger()
			phone = tablet
		}},
		{"an update keeps the owner and the session", func(t *testing.T) {
			v.look() // the helper of the old version runs now
			// Pages are open during the update, and ask all the time.
			v.must(`sudo systemd-run -q --unit pages -p User=knurlos sh -c "while :; do curl -s -m 5 --unix-socket /run/knurlos-helper.sock http://helper/look >/dev/null; done"`)
			old := v.must("knurlos version")
			out := v.must("sudo apt-get install -y ./newer.deb 2>&1")
			v.must("sudo systemctl stop pages")
			if out, err := v.Run("systemctl is-active knurlos-helper.socket"); err != nil {
				t.Errorf("nobody can ask the helper, its socket is %s:\n%s", out, v.must("sudo journalctl -q --no-pager -u knurlos-helper.socket"))
			}
			if strings.Contains(out, "code:") || strings.Contains(out, "https://") {
				t.Errorf("an update shows the welcome text:\n%s", out)
			}
			if now := v.must("knurlos version"); now == old {
				t.Errorf("the version is still %s", now)
			}
			if exe := v.must("sudo readlink /proc/$(systemctl show -P MainPID knurlos-panel)/exe"); strings.Contains(exe, "deleted") {
				t.Error("the old program still runs")
			}
			phone.wantPerson("João")
			if !bytes.Equal(phone.cert, cert) {
				t.Error("the certificate is new")
			}
			v.look()
			if exe := v.must("sudo readlink /proc/$(systemctl show -P MainPID knurlos-helper)/exe"); strings.Contains(exe, "deleted") {
				t.Error("the old helper still runs")
			}
			out = v.must("sudo knurlos welcome")
			if find(t, address, out); strings.Contains(out, "code") {
				t.Errorf("with an owner there is no setup:\n%s", out)
			}
		}},
		{"remove keeps the account", func(t *testing.T) {
			v.must("sudo apt-get remove -y knurlos 2>&1")
			if now := v.must(listening); now != before {
				t.Errorf("open ports after the remove:\n%s", now)
			}
			v.must("sudo test -s /var/lib/knurlos/panel.db && sudo test ! -e /run/knurlos-helper.sock")
			v.must("sudo apt-get install -y ./newer.deb 2>&1")
			phone.wantPerson("João")
		}},
		{"purge takes all away", func(t *testing.T) {
			v.must("sudo apt-get purge -y knurlos 2>&1")
			if left := v.must("sudo find / /run -xdev -name '*knurl*' -not -path '/home/*'"); left != "" {
				t.Errorf("still there:\n%s", left)
			}
		}},
	})
}

func TestInstallWithPortInUse(t *testing.T) {
	t.Parallel()
	v := server(t)
	v.must("sudo systemd-run -q --unit other python3 -m http.server 443 && sleep 1 && curl -sf http://localhost:443/ >/dev/null")
	out := v.must("sudo apt-get install -y ./knurlos.deb 2>&1")
	if !strings.Contains(out, "Another program uses port 443.") || strings.Contains(out, "Setup code") {
		t.Fatalf("the install does not say what is wrong:\n%s", out)
	}
	// The person types what the text says.
	commands := regexp.MustCompile(`(?m)^    (sudo|echo) .*$`).FindAllString(out, -1)
	if len(commands) != 4 {
		t.Fatalf("%d commands in:\n%s", len(commands), out)
	}
	out = v.must(strings.Join(commands, " && "))
	if a := find(t, address, out); a != "https://10.0.2.15:8443" {
		t.Errorf("the address is %s", a)
	}
	phone := v.browser(t, 8443)
	phone.want("GET", "/", nil, 200, "KnurlOS")
	phone.want("POST", "/api/setup", map[string]string{"code": find(t, setupCode, out), "name": "Ana", "password": password}, 201, "Ana")

	// The address without a port goes to the right one.
	phone.http.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	a, err := phone.http.Get(fmt.Sprintf("http://127.0.0.1:%d/", v.Port(80)))
	if err != nil {
		t.Fatal(err)
	}
	a.Body.Close()
	if to := a.Header.Get("Location"); to != "https://127.0.0.1:8443/" {
		t.Errorf("http:// leads to %q", to)
	}
	// A purge also takes the setting away.
	v.must("sudo apt-get purge -y knurlos 2>&1 && ! sudo test -e /etc/knurlos")
}

func TestInstallWithoutCable(t *testing.T) {
	t.Parallel()
	v := server(t)
	v.must(`sudo systemd-run -q --unit install sh -c '
		until [ "$(cat /sys/class/net/en*/carrier)" = 0 ]; do sleep 0.2; done
		apt-get install -y /home/debian/knurlos.deb >/home/debian/out 2>&1; echo "ended with $?" >>/home/debian/out'`)
	v.Cable(false)
	time.Sleep(time.Second)
	if _, err := v.browser(t, 443).http.Get(fmt.Sprintf("https://127.0.0.1:%d/", v.Port(443))); err == nil || errors.Is(err, syscall.ECONNREFUSED) {
		t.Fatalf("the cable is not out: %v", err)
	}
	time.Sleep(10 * time.Second) // nobody can look in the machine now
	v.Cable(true)
	var out string
	for end := time.Now().Add(time.Minute); !strings.Contains(out, "ended with"); time.Sleep(time.Second) {
		if time.Now().After(end) {
			t.Fatalf("the install does not end:\n%s", out)
		}
		out, _ = v.Run("cat out")
	}
	if !strings.Contains(out, "ended with 0") || !strings.Contains(out, "Connect the network cable, then type sudo knurlos welcome.") {
		t.Fatalf("the install does not ask for the cable:\n%s", out)
	}
	out = v.must("sudo knurlos welcome")
	find(t, address, out)
	phone := v.browser(t, 443)
	phone.want("POST", "/api/setup", map[string]string{"code": find(t, setupCode, out), "name": "Ana", "password": password}, 201, "Ana")
}
