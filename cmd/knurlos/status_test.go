package main

import (
	"encoding/json"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestStatusCommand(t *testing.T) {
	dir, err := os.MkdirTemp("/tmp", "knurlos")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	old := helperSocket
	helperSocket = filepath.Join(dir, "helper.sock")
	t.Cleanup(func() { helperSocket = old })
	panelDir := startPanel(t)

	if code, out, errs := run(t, "status"); code != 1 || out != "" || errs != "The helper does not answer. Type systemctl status knurlos-helper to see why.\n" {
		t.Errorf("without the helper: code %d, out %q, errs %q", code, out, errs)
	}

	l, err := net.Listen("unix", helperSocket)
	if err != nil {
		t.Fatal(err)
	}
	h := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Write([]byte(`{"now":"2026-12-31T10:24:00Z","host":"nas"}`))
	})}
	go h.Serve(l)
	defer h.Close()
	code, out, errs := run(t, "status")
	var answer struct {
		Now      string
		Findings []struct{ Key string }
		Facts    struct{ Host string }
	}
	if err := json.Unmarshal([]byte(out), &answer); code != 0 || errs != "" || err != nil {
		t.Fatalf("code %d, errs %q, %v in %q", code, errs, err, out)
	}
	if answer.Now != "2026-12-31T10:24:00Z" || answer.Facts.Host != "nas" || len(answer.Findings) != 1 || answer.Findings[0].Key != "unseen" {
		t.Errorf("%+v", answer)
	}
	if !strings.HasPrefix(out, "{\n  \"now\": ") || !strings.HasSuffix(out, "}\n") {
		t.Errorf("not in lines: %q", out)
	}

	if os.Getuid() == 0 {
		t.Skip("root has all rights")
	}
	if err := os.Chmod(filepath.Join(panelDir, "control.sock"), 0); err != nil {
		t.Fatal(err)
	}
	if code, out, errs := run(t, "status"); code != 1 || out != "" || errs != "Only the administrator can do this. Type sudo knurlos status.\n" {
		t.Errorf("without root: code %d, out %q, errs %q", code, out, errs)
	}
}
