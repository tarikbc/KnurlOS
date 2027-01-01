package panel

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type running struct {
	state, run string
	stop       context.CancelFunc
	end        chan error
}

func start(t *testing.T) *running {
	t.Helper()
	return startWith(t, Source{})
}

func startWith(t *testing.T, source Source) *running {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "knurlos") // the path of a socket must be short
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	return startIn(t, dir, source)
}

func startIn(t *testing.T, dir string, source Source) *running {
	t.Helper()
	ctx, stop := context.WithCancel(context.Background())
	r := &running{filepath.Join(dir, "state"), filepath.Join(dir, "run"), stop, make(chan error, 1)}
	os.Mkdir(r.state, 0o700)
	os.Mkdir(r.run, 0o750)
	go func() { r.end <- Run(ctx, r.state, r.run, source) }()
	t.Cleanup(stop)
	for range 300 {
		if c, err := net.Dial("unix", filepath.Join(r.run, "control.sock")); err == nil {
			c.Close()
			return r
		}
		select {
		case err := <-r.end:
			t.Fatalf("the panel ended: %v", err)
		case <-time.After(10 * time.Millisecond):
		}
	}
	t.Fatal("the panel does not start")
	return nil
}

func (r *running) client(socket string) *http.Client {
	return &http.Client{Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return new(net.Dialer).DialContext(ctx, "unix", filepath.Join(r.run, socket))
	}}}
}

func (r *running) wait(t *testing.T) error {
	t.Helper()
	select {
	case err := <-r.end:
		return err
	case <-time.After(5 * time.Second):
		t.Fatal("the panel does not stop")
		return nil
	}
}

// setup makes the owner, as the screens do it.
func (r *running) setup(t *testing.T, code string) int {
	t.Helper()
	body := fmt.Sprintf(`{"code":%q,"name":"João","password":"correct horse"}`, code)
	q, _ := http.NewRequest("POST", "http://panel/api/setup", strings.NewReader(body))
	q.Header.Set("X-Forwarded-For", "192.0.2.1") // as the gate does it
	a, err := r.client("panel.sock").Do(q)
	if err != nil {
		t.Fatal(err)
	}
	a.Body.Close()
	return a.StatusCode
}

func TestSocketRights(t *testing.T) {
	r := start(t)
	for name, want := range map[string]os.FileMode{"panel.sock": 0o660, "control.sock": 0o600} {
		i, err := os.Stat(filepath.Join(r.run, name))
		if err != nil || i.Mode().Perm() != want {
			t.Errorf("%s: %v, %v", name, i.Mode().Perm(), err)
		}
	}
}

func TestAskCode(t *testing.T) {
	r := start(t)
	code, owner, err := AskCode(t.Context(), r.run)
	if err != nil || owner || len(code) != 7 {
		t.Fatalf("%q, %v, %v", code, owner, err)
	}
	if s := r.setup(t, code); s != 201 {
		t.Fatalf("setup: %d", s)
	}
	if _, owner, err = AskCode(t.Context(), r.run); err != nil || !owner {
		t.Fatalf("with an owner: %v, %v", owner, err)
	}
}

func TestTheGateCannotMakeCodes(t *testing.T) {
	r := start(t)
	a, err := r.client("panel.sock").Post("http://panel/code", "application/json", nil)
	if err != nil {
		t.Fatal(err)
	}
	if b, _ := io.ReadAll(a.Body); a.StatusCode == 200 || strings.Contains(string(b), "code\":") {
		t.Fatalf("%d %s", a.StatusCode, b)
	}
}

// The installer and `knurlos welcome` must not make a code that signs an owner out.
func TestAskSetupCode(t *testing.T) {
	r := start(t)
	code, owner, err := AskSetupCode(t.Context(), r.run)
	if err != nil || owner || len(code) != 7 {
		t.Fatalf("%q, %v, %v", code, owner, err)
	}
	if s := r.setup(t, code); s != 201 {
		t.Fatalf("setup: %d", s)
	}
	if code, owner, err = AskSetupCode(t.Context(), r.run); err != nil || !owner || code != "" {
		t.Fatalf("with an owner: %q, %v, %v", code, owner, err)
	}
}

func TestAskCodeWithoutPanel(t *testing.T) {
	if _, _, err := AskCode(t.Context(), t.TempDir()); !errors.Is(err, ErrNoPanel) {
		t.Fatal(err)
	}
}

func TestStopIsClean(t *testing.T) {
	r := start(t)
	c, err := net.Dial("unix", filepath.Join(r.run, "panel.sock"))
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	const body = `{"code":"ABC-DEF"}`
	fmt.Fprintf(c, "POST /api/setup/check HTTP/1.1\r\nHost: nas.local\r\nX-Forwarded-For: 192.0.2.1\r\nContent-Length: %d\r\n\r\n%s", len(body), body[:5])
	time.Sleep(100 * time.Millisecond) // the panel reads the first half now
	r.stop()
	time.Sleep(100 * time.Millisecond)
	fmt.Fprint(c, body[5:])
	c.SetReadDeadline(time.Now().Add(3 * time.Second))
	b := make([]byte, 100)
	n, err := c.Read(b)
	if err != nil || !strings.HasPrefix(string(b[:n]), "HTTP/1.1 410") {
		t.Fatalf("the request did not end well: %q, %v", b[:n], err)
	}
	if err := r.wait(t); err != nil {
		t.Fatal(err)
	}
	if left, _ := filepath.Glob(filepath.Join(r.run, "*")); len(left) != 0 {
		t.Fatalf("sockets are still there: %v", left)
	}
}

func TestStopDoesNotWaitForever(t *testing.T) {
	r := start(t)
	c, err := net.Dial("unix", filepath.Join(r.run, "panel.sock"))
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	fmt.Fprint(c, "POST /api/signin HTTP/1.1\r\nHost: nas.local\r\nX-Forwarded-For: 192.0.2.1\r\nContent-Length: 100\r\n\r\n{")
	time.Sleep(100 * time.Millisecond)
	r.stop()
	if err := r.wait(t); err != nil {
		t.Fatal(err)
	}
}

func TestOldSocketFile(t *testing.T) {
	dir, err := os.MkdirTemp("/tmp", "knurlos")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	os.Mkdir(filepath.Join(dir, "run"), 0o750)
	for _, name := range []string{"panel.sock", "control.sock"} { // as after a crash
		l, err := net.ListenUnix("unix", &net.UnixAddr{Name: filepath.Join(dir, "run", name), Net: "unix"})
		if err != nil {
			t.Fatal(err)
		}
		l.SetUnlinkOnClose(false)
		l.Close()
	}
	r := startIn(t, dir, Source{})
	if a, err := r.client("panel.sock").Get("http://panel/api/state"); err != nil || a.StatusCode != 200 {
		t.Fatalf("%v, %v", a, err)
	}
}

func TestRunNeedsItsFolders(t *testing.T) {
	if err := Run(t.Context(), "", "", Source{}); err == nil {
		t.Fatal("it runs without folders")
	}
}
