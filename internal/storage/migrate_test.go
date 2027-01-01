package storage

import (
	"os"
	"path/filepath"
	"testing"
)

func TestMigrationSource(t *testing.T) {
	dir := t.TempDir()
	diskFile(t, dir, "Photos/picture", "photo")
	if err := os.Link(filepath.Join(dir, "Photos/picture"), filepath.Join(dir, "Photos/second")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("../Photos/picture", filepath.Join(dir, "link")); err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	before, err := migrationDigest(t.Context(), root)
	if err != nil || before.Files != 4 || before.Bytes != 5 {
		t.Fatal(before, err)
	}
	after, err := migrationDigest(t.Context(), root)
	if err != nil || before != after {
		t.Fatal("unstable manifest", err)
	}
	diskFile(t, dir, "Photos/second", "other")
	after, err = migrationDigest(t.Context(), root)
	if err != nil || before == after {
		t.Fatal("content change missed")
	}
	if err := os.Chmod(filepath.Join(dir, "Photos/picture"), 0700); err != nil {
		t.Fatal(err)
	}
	access, err := migrationDigest(t.Context(), root)
	if err != nil || access == after {
		t.Fatal("permission change missed")
	}
	p := Plan{Disks: []Disk{{ID: "dest", Physical: "physical", State: "blank"}}, Intent: Intent{Action: "migrate", Source: "source"}}
	src := Disk{ID: "source", Physical: "physical", State: "kept", Format: "ext4"}
	if _, err := migrationSource(Inventory{Disks: []Disk{src}}, p); err == nil {
		t.Fatal("same physical disk")
	}
	src.Physical = "old"
	if _, err := migrationSource(Inventory{Disks: []Disk{src}}, p); err != nil {
		t.Fatal(err)
	}
}

func TestMigrationOutOfSpace(t *testing.T) {
	if err := copyFailure([]byte("cp: cannot create ordinary file 'private': No space left on device\n")); err.Error() != "space" {
		t.Fatal(err)
	}
	if err := copyFailure([]byte("cp: cannot read 'private': Input/output error\n")); err.Error() != "copy_failed" {
		t.Fatal(err)
	}
}
