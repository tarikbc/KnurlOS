package vm

import (
	"crypto/rand"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

// This address exists only as a local route inside the disposable guest.
// The gate must refuse loopback, its own subnet, redirects and private IPs.
// Do not relax that policy for the fixture. QEMU also blocks all egress.
const receiverIP = "93.184.216.34"

// The TLS receiver uses its own monotonic clock, independently from the
// gate and panel. No hostname, client address or private path is logged.
const receiverProgram = `
import http.server, socketserver, ssl, threading, time
ctx = ssl.SSLContext(ssl.PROTOCOL_TLS_SERVER)
ctx.load_cert_chain("/run/monitor.crt", "/run/monitor.key")
lock = threading.Lock()
last = None
silent = False

def event(kind):
    with open("/run/monitor.events", "a") as f:
        print(kind, int(time.monotonic()), file=f)

class Check(http.server.BaseHTTPRequestHandler):
    def log_message(self, *args):
        pass

    def do_GET(self):
        global last, silent
        if (not self.path.startswith("/check/") or self.headers.get("Host") != "monitor.example.net"
            or any(k.lower() not in ("host", "connection") for k in self.headers)):
            event("unexpected-data")
            self.send_error(400)
            return
        with lock:
            last = time.monotonic()
            event("signal")
            if silent:
                event("recovered")
                silent = False
        self.send_response(204)
        self.end_headers()

class Mail(socketserver.StreamRequestHandler):
    def handle(self):
        self.wfile.write(b"220 SMTP\r\n")
        while True:
            line = self.rfile.readline(4096)
            if not line:
                return
            reply = b"250 OK"
            if line.startswith(b"EHLO"):
                reply = b"250-monitor\r\n250 AUTH PLAIN"
            elif line.startswith(b"AUTH PLAIN "):
                reply = b"235 OK"
            elif line.startswith(b"DATA"):
                self.wfile.write(b"354 send\r\n")
                data = b""
                while True:
                    part = self.rfile.readline(4096)
                    if not part or len(data) > 8192:
                        event("unexpected-data")
                        return
                    if part == b".\r\n":
                        break
                    data += part
                if b"Subject:" not in data or b"/srv/" in data or b"/check/" in data:
                    event("unexpected-data")
                event("mail")
            elif line.startswith(b"QUIT"):
                self.wfile.write(b"221 goodbye\r\n")
                return
            self.wfile.write(reply + b"\r\n")

for port, handler in ((443, Check), (465, Mail)):
    server = socketserver.TCPServer(("0.0.0.0", port), handler)
    server.socket = ctx.wrap_socket(server.socket, server_side=True)
    threading.Thread(target=server.serve_forever, daemon=True).start()
event("ready")
while True:
    with lock:
        if last is not None and not silent and time.monotonic() - last >= 300:
            silent = True
            event("warning")
    time.sleep(0.2)
`

func TestAlertDelivery(t *testing.T) {
	t.Parallel()
	v := server(t)
	v.must(`sudo install -d /etc/knurlos &&
 echo KNURLOS_PORT=8443 | sudo tee /etc/knurlos/gate.env >/dev/null &&
 sudo ip route add local ` + receiverIP + `/32 dev lo &&
 echo "` + receiverIP + ` monitor.example.net monitor.example.net." | sudo tee -a /etc/hosts >/dev/null &&
 sudo openssl req -x509 -newkey ec -pkeyopt ec_paramgen_curve:prime256v1 -nodes -days 1 -subj "/CN=monitor.example.net" -addext "subjectAltName=DNS:monitor.example.net" -keyout /run/monitor.key -out /run/monitor.crt &&
 sudo install -m644 /run/monitor.crt /usr/local/share/ca-certificates/monitor.crt &&
 sudo update-ca-certificates >/dev/null &&
 sudo tee /run/monitor.py >/dev/null <<'PY'
` + receiverProgram + `
PY
sudo systemd-run -q --unit=monitor python3 /run/monitor.py &&
 for i in $(seq 1 50); do test -s /run/monitor.events && exit 0; sleep .1; done
 sudo journalctl -q -u monitor;exit 1`)
	code := find(t, setupCode, v.must("sudo apt-get install -y ./knurlos.deb 2>&1"))
	phone := v.browser(t, 8443)
	phone.http.Timeout = 15 * time.Second
	phone.want("POST", "/api/setup", map[string]string{"code": code, "name": "Alex", "password": password}, 201, "alex")
	signalSecret, mailSecret := rand.Text(), rand.Text()
	type result struct {
		Enabled                      bool
		Attempt, Accepted, Confirmed time.Time
		Problem, ID                  string
	}
	call := func(path string, body map[string]string) result {
		t.Helper()
		method := "GET"
		if body != nil {
			method = "POST"
		}
		status, text, err := phone.call(method, "/api/"+path, body)
		if strings.Contains(text, signalSecret) || strings.Contains(text, mailSecret) {
			t.Fatal("secret in an API response")
		}
		var r result
		if err != nil || status != 200 || json.Unmarshal([]byte(text), &r) != nil {
			t.Fatalf("request %s: status %d, error %v", path, status, err)
		}
		return r
	}
	if call("signal", nil).Enabled {
		t.Fatal("signal on before consent")
	}
	mail := call("alerts/email", map[string]string{"password": password, "host": "monitor.example.net", "to": "sample@example.net", "username": "sender@example.net", "appPassword": mailSecret})
	if mail.Accepted.IsZero() || !mail.Confirmed.IsZero() || mail.ID == "" {
		t.Fatalf("unconfirmed test email: %+v", mail)
	}
	if call("alerts/confirm", map[string]string{"id": mail.ID}).Confirmed.IsZero() {
		t.Fatal("no confirmation after receipt")
	}
	v.must("sudo grep -q '^mail ' /run/monitor.events")
	first := call("signal", map[string]string{"password": password, "action": "set", "url": "https://monitor.example.net/check/" + signalSecret})
	if !first.Enabled || first.Accepted.IsZero() || first.Problem != "" {
		t.Fatalf("initial signal: %+v", first)
	}
	v.must("sudo ip route add unreachable " + receiverIP + "/32 && sudo ip route del local " + receiverIP + "/32 dev lo")
	t.Log("Both TLS receivers accepted their tests. The monitor route is down.")
	start := time.Now()
	for i := 1; i <= 5; i++ {
		time.Sleep(time.Until(start.Add(time.Duration(i)*time.Minute + 10*time.Second)))
		s := call("signal", nil)
		if !s.Accepted.Equal(first.Accepted) || s.Problem != "unreachable" || s.Attempt.Sub(first.Attempt).Round(time.Minute) != time.Duration(i)*time.Minute {
			t.Fatalf("minute %d: %+v", i, s)
		}
		events := v.must("sudo cat /run/monitor.events")
		if strings.Count(events, "signal ") != 1 || strings.Contains(events, "warning ") != (i == 5) {
			t.Fatalf("minute %d: %s", i, events)
		}
	}
	t.Log("The monitor raised a warning after five minutes of silence.")
	v.must("sudo ip route add local " + receiverIP + "/32 dev lo")
	for end := start.Add(385 * time.Second); time.Now().Before(end); time.Sleep(2 * time.Second) {
		s := call("signal", nil)
		if s.Accepted.After(first.Accepted) && s.Problem == "" {
			break
		}
	}
	stopped := call("signal", map[string]string{"password": password, "action": "stop"})
	if stopped.Enabled {
		t.Fatal("signal still on")
	}
	events := v.must("sudo cat /run/monitor.events")
	if strings.Contains(events, "unexpected-data") || strings.Count(events, "signal ") != 2 || strings.Count(events, "warning ") != 1 || strings.Count(events, "recovered ") != 1 {
		t.Fatal(events)
	}
	t.Log("The monitor received a recovery signal.")
	audit := v.must("sudo journalctl -q --no-pager -u 'knurlos*' -u monitor; sudo ps eww -C knurlos")
	if strings.Contains(audit, signalSecret) || strings.Contains(audit, mailSecret) {
		t.Fatal("secret in logs or process metadata")
	}
}
