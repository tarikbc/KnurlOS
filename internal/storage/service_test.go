package storage

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestStoragePlanBinding(t *testing.T) {
	dir := t.TempDir()
	p := Plan{ID: "AAAAAAAAAAAAAAAAAAAAAAAAAA", Intent: Intent{Action: "keep", Revision: "a", IDs: []string{"disk"}}, Actor: 1, Expires: time.Now().Add(5 * time.Minute)}
	if err := saveReview(dir, p); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(filepath.Join(dir, "review-"+p.ID))
	if string(data) == "" {
		t.Fatal("no receipt")
	}
	for _, kind := range []string{"owner", "folder", "disk", "expiry", "action", "unchanged"} {
		v := p
		switch kind {
		case "owner":
			v.Actor++
		case "folder":
			v.Intent.Folders = []string{"more"}
		case "disk":
			v.Intent.IDs = []string{"other"}
		case "expiry":
			v.Expires = v.Expires.Add(time.Minute)
		case "action":
			v.Intent.Action = "create"
		}
		if reviewed(dir, v) != (kind == "unchanged") {
			t.Error(kind)
		}
	}
}
func TestStorageInvalidRoute(t *testing.T) {
	v := Serve(context.Background(), Request{Op: "arbitrary", Actor: 1})
	if v.Error != "bad_request" {
		t.Fatal(v)
	}
}
