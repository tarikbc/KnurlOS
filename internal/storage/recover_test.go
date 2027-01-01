package storage

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tarikbc/KnurlOS/internal/unlock"
)

func TestRestoreOwnership(t *testing.T) {
	d := Disk{Serial: "MATCH", UUID: sampleUUID, Format: "crypto_LUKS", State: "encrypted"}
	member := unlock.Identity{Number: 1, UUID: sampleUUID, Serial: d.Serial}
	fs := "fe202010-0000-4332-8111-abcabcabcabc"
	s := portableSettings{Version: 1, Owner: "alex", At: time.Now().UTC(), Members: []unlock.Identity{member}, Filesystem: fs, Recovery: "groups"}
	raw, _ := json.Marshal(s)
	v, err := decodeSettings(raw, fs, []Disk{d})
	if err != nil || v.Owner != "alex" || len(v.Members) != 1 {
		t.Fatal(v, err)
	}
	for _, bad := range []string{
		strings.Replace(string(raw), `"version":1`, `"version":2`, 1),
		strings.Replace(string(raw), "alex", "../root", 1),
		strings.Replace(string(raw), "MATCH", "SECOND", 1),
		strings.Replace(string(raw), fs, sampleUUID, 1),
		strings.Replace(string(raw), sampleUUID, fs, 1),
		strings.Replace(string(raw), "{", `{"sessions":[],"units":["evil.service"],`, 1),
		strings.Replace(string(raw), "{", `{"owner":"intruder",`, 1),
		string(raw) + "{}",
	} {
		if _, err := decodeSettings([]byte(bad), fs, []Disk{d}); err == nil {
			t.Error("untrusted metadata", bad)
		}
	}
	if _, err := decodeSettings(raw, fs, []Disk{d, d}); err == nil {
		t.Fatal("different disk set accepted")
	}
	public, _ := json.Marshal(v.review())
	for _, name := range []string{"MATCH", sampleUUID, "groups", fs} {
		if bytes.Contains(public, []byte(name)) {
			t.Fatal("private field in review")
		}
	}
}

func TestRestoreKeyFileType(t *testing.T) {
	dir := t.TempDir()
	diskFile(t, dir, "private/recovery", "invalid")
	if err := os.Chmod(filepath.Join(dir, "private"), 0700); err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	if _, err := recoveryBytes(root); err == nil {
		t.Fatal("invalid paper allowed")
	}
	diskFile(t, dir, "private/recovery", strings.Repeat("054288", 8))
	key, err := recoveryBytes(root)
	if err != nil || len(key) != 48 {
		t.Fatal("valid recovery file rejected", err)
	}
	clear(key)
	diskFile(t, dir, "paper", strings.Repeat("054288", 8))
	if err := os.Rename(filepath.Join(dir, "private/recovery"), filepath.Join(dir, "previous")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("../paper", filepath.Join(dir, "private/recovery")); err != nil {
		t.Fatal(err)
	}
	if _, err := recoveryBytes(root); err == nil {
		t.Fatal("symlinked paper allowed")
	}
}
