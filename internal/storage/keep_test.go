package storage

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestKeepPermissions(t *testing.T) {
	before := encodeACL([]aclEntry{{1, 7, noID}, {4, 5, noID}, {8, 7, 22}, {16, 5, noID}, {32, 0, noID}})
	after, err := addACL(before, 0750, 44)
	if err != nil {
		t.Fatal(err)
	}
	entries, err := decodeACL(after)
	if err != nil || !slices.Equal(entries, []aclEntry{{1, 7, noID}, {4, 5, noID}, {8, 7, 22}, {8, 5, 44}, {16, 5, noID}, {32, 0, noID}}) {
		t.Fatal(entries, err)
	}
	if _, err := addACL(after, 0750, 44); err == nil {
		t.Fatal("existing group overwritten")
	}
	masked := encodeACL([]aclEntry{{1, 7, noID}, {4, 5, noID}, {8, 7, 22}, {16, 4, noID}, {32, 0, noID}})
	if _, err := addACL(masked, 0740, 44); err == nil {
		t.Fatal("mask change made a hidden right effective")
	}
	if _, err := addACL([]byte("bad acl"), 0755, 44); err == nil {
		t.Fatal("invalid ACL accepted")
	}
	plain, err := addACL(nil, 0700, 44)
	if err != nil || !bytes.Equal(plain, encodeACL([]aclEntry{{1, 7, noID}, {4, 0, noID}, {8, 5, 44}, {16, 5, noID}, {32, 0, noID}})) {
		t.Fatal(plain, err)
	}
}

func TestKeepCollision(t *testing.T) {
	dir := t.TempDir()
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	if err := os.Mkdir(filepath.Join(dir, "Photos"), 0700); err != nil {
		t.Fatal(err)
	}
	before, err := listFolders(root, "ext4", sampleUUID)
	if err != nil {
		t.Fatal(err)
	}
	if names, err := selectedFolders(root, before, sampleUUID, nil); len(names) != 0 || err != nil {
		t.Fatal("implicit sharing", names, err)
	}
	id := before.Folders[0].ID
	if names, err := selectedFolders(root, before, sampleUUID, []string{id}); err != nil || !slices.Equal(names, []string{"Photos"}) {
		t.Fatal("selection", names, err)
	}
	if err := os.Symlink(t.TempDir(), filepath.Join(dir, "knurlos")); err != nil {
		t.Fatal(err)
	}
	if _, err := selectedFolders(root, before, sampleUUID, nil); err == nil {
		t.Fatal("replaced folder")
	}
}
