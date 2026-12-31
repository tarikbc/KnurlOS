package main

import (
	"context"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"testing"
	"time"
)

// startPanel runs the mode "panel" as systemd does it.
func startPanel(t *testing.T) (runDir string) {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "knurlos") // the path of a socket must be short
	if err != nil {
		t.Fatal(err)
	}
	runDir = filepath.Join(dir, "run")
	os.Mkdir(runDir, 0o750)
	os.Mkdir(filepath.Join(dir, "state"), 0o700)
	t.Setenv("STATE_DIRECTORY", filepath.Join(dir, "state"))
	t.Setenv("RUNTIME_DIRECTORY", runDir)
	end := make(chan int, 1)
	go func() {
		code, _, _ := run(t, "panel")
		end <- code
	}()
	t.Cleanup(func() {
		syscall.Kill(os.Getpid(), syscall.SIGTERM) // as systemd stops it
		select {
		case code := <-end:
			if code != 0 {
				t.Errorf("the panel ended with %d", code)
			}
		case <-time.After(5 * time.Second):
			t.Error("the panel does not stop")
		}
		os.RemoveAll(dir)
	})
	for range 300 {
		if c, err := net.Dial("unix", filepath.Join(runDir, "control.sock")); err == nil {
			c.Close()
			return runDir
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("the panel does not start")
	return ""
}

func post(t *testing.T, runDir, path, body string) int {
	t.Helper()
	c := &http.Client{Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return new(net.Dialer).DialContext(ctx, "unix", filepath.Join(runDir, "panel.sock"))
	}}}
	defer c.CloseIdleConnections()
	r, err := http.NewRequest("POST", "http://panel"+path, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	r.Header.Set("X-Forwarded-For", "192.0.2.1") // as the gate does it
	a, err := c.Do(r)
	if err != nil {
		t.Fatal(err)
	}
	a.Body.Close()
	return a.StatusCode
}

func TestCodeCommand(t *testing.T) {
	dir := startPanel(t)
	form := regexp.MustCompile(`^Code: ([A-Z0-9]{3}-[A-Z0-9]{3})\n(.*)\n$`)

	code, out, errs := run(t, "code")
	m := form.FindStringSubmatch(out)
	if code != 0 || errs != "" || m == nil || m[2] != "It works one time." {
		t.Fatalf("code %d, out %q, errs %q", code, out, errs)
	}
	if s := post(t, dir, "/api/setup/check", `{"code":"`+m[1]+`"}`); s != 204 {
		t.Fatalf("the panel does not take the code: %d", s)
	}
	if s := post(t, dir, "/api/setup", `{"code":"`+m[1]+`","name":"João","password":"correct horse"}`); s != 201 {
		t.Fatalf("setup: %d", s)
	}

	_, out, _ = run(t, "code")
	m = form.FindStringSubmatch(out)
	if m == nil || m[2] != `It works one time, for 1 hour. Open the panel and tap "I forgot the password".` {
		t.Fatalf("with an owner: %q", out)
	}
	if s := post(t, dir, "/api/reset", `{"code":"`+m[1]+`","password":"new password"}`); s != 200 {
		t.Fatalf("reset: %d", s)
	}
}

func TestCodeCommandWithoutPanel(t *testing.T) {
	t.Setenv("RUNTIME_DIRECTORY", t.TempDir())
	code, out, errs := run(t, "code")
	if code != 1 || out != "" || errs != "The panel does not run. Type systemctl status knurlos-panel to see why.\n" {
		t.Fatalf("code %d, out %q, errs %q", code, out, errs)
	}
}

func TestCodeCommandWithoutRights(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root has all rights")
	}
	dir := startPanel(t)
	if err := os.Chmod(filepath.Join(dir, "control.sock"), 0); err != nil {
		t.Fatal(err)
	}
	code, out, errs := run(t, "code")
	if code != 1 || out != "" || errs != "Only the administrator can do this. Type sudo knurlos code.\n" {
		t.Fatalf("code %d, out %q, errs %q", code, out, errs)
	}
}

func TestWelcome(t *testing.T) {
	file, state := gateFile, gateState
	gateState = t.TempDir()
	gateFile = filepath.Join(gateState, "gate.env")
	defer func() { gateFile, gateState = file, state }()

	t.Setenv("RUNTIME_DIRECTORY", t.TempDir())
	if code, out, errs := run(t, "welcome"); code != 1 || out != "" || errs != "The panel does not run. Type systemctl status knurlos-panel to see why.\n" {
		t.Fatalf("without the panel: code %d, out %q, errs %q", code, out, errs)
	}
	dir := startPanel(t)

	other, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	go func() {
		for {
			c, err := other.Accept()
			if err != nil {
				return
			}
			c.Close()
		}
	}()
	_, port, _ := net.SplitHostPort(other.Addr().String())
	os.WriteFile(gateFile, []byte("KNURLOS_PORT="+port+"\n"), 0o644)
	if code, out, errs := run(t, "welcome"); code != 1 || errs != "" || !strings.Contains(out, "Another program uses port "+port+".") {
		t.Fatalf("with a port in use: code %d, out %q, errs %q", code, out, errs)
	}
	os.WriteFile(gateFile, []byte("KNURLOS_PORT=80\n"), 0o644)
	if code, out, errs := run(t, "welcome"); code != 1 || out != "" || !strings.Contains(errs, "KNURLOS_PORT=80") {
		t.Fatalf("with a bad port: code %d, out %q, errs %q", code, out, errs)
	}

	if err := os.Chmod(filepath.Join(dir, "control.sock"), 0); err != nil {
		t.Fatal(err)
	}
	if code, _, errs := run(t, "welcome"); os.Getuid() != 0 && (code != 1 || errs != "Only the administrator can do this. Type sudo knurlos welcome.\n") {
		t.Fatalf("without rights: code %d, errs %q", code, errs)
	}
}

func TestPanelSaysWhyItEnds(t *testing.T) {
	t.Setenv("STATE_DIRECTORY", "")
	t.Setenv("RUNTIME_DIRECTORY", "")
	if code, _, errs := run(t, "panel"); code != 1 || !strings.Contains(errs, "STATE_DIRECTORY") {
		t.Fatalf("code %d, errs %q", code, errs)
	}
}
