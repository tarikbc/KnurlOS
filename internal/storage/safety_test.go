package storage

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestInactiveBootAlias(t *testing.T) {
	for _, alias := range []string{"disk/by-id/ata-boot", "disk/by-path/pci-1"} {
		root := diskFixture(t)
		f := filepath.Join(root, "run/udev/data/b8:16")
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		diskFile(t, root, "run/udev/data/b8:16", string(b)+"\nS:"+alias+"\n")
		diskFile(t, root, "etc/fstab", "/dev/"+alias+" /boot ext4 defaults 0 2\n")
		_, devices := scanFixture(t, root)
		if devices["sdb"].State != "excluded" {
			t.Fatal("inactive boot drive eligible")
		}
	}
}
func TestMigrationIncludesRoot(t *testing.T) {
	path := t.TempDir()
	r, err := os.OpenRoot(path)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	a, err := migrationDigest(t.Context(), r)
	if err != nil {
		t.Fatal(err)
	}
	if os.Chmod(path, 0751) != nil {
		t.Fatal("chmod")
	}
	b, err := migrationDigest(t.Context(), r)
	if err != nil || a == b {
		t.Fatal("root permissions not verified")
	}
}
func TestReviewedExistingVolume(t *testing.T) {
	p := Plan{Actor: 3, Intent: Intent{Action: "create", Revision: "rev"}, Disks: []Disk{{ID: "one", State: "kept", Format: "ext4", binding: "a"}}}
	dir := t.TempDir()
	if checkedExisting(dir, p) {
		t.Fatal("missing preview")
	}
	if err := markPreview(dir, p, p.Disks[0]); err != nil {
		t.Fatal(err)
	}
	if !checkedExisting(dir, p) {
		t.Fatal("reviewed target missing")
	}
	p.Actor = 2
	if checkedExisting(dir, p) {
		t.Fatal("other owner")
	}
	p.Actor = 3
	p.Disks[0].binding = "b"
	if checkedExisting(dir, p) {
		t.Fatal("disk changed")
	}
}
func TestLayoutToolSupport(t *testing.T) {
	for _, v := range []struct {
		text string
		ok   bool
	}{{"", false}, {"extref block-group-tree-extra", false}, {"extref block-group-tree", true}} {
		if supportsLayout(strings.Fields(v.text)) != v.ok {
			t.Fatal(v)
		}
	}
}
func TestNoHiddenMigrationTree(t *testing.T) {
	for _, caseOf := range []struct {
		id, subs string
		ok       bool
	}{{"5\n", "", true}, {"257", "", false}, {"5", "ID 257 gen 7 path private", false}, {"", "", false}} {
		if wholeTree([]byte(caseOf.id), []byte(caseOf.subs)) != caseOf.ok {
			t.Fatal(caseOf)
		}
	}
}

func TestKeptFolderProof(t *testing.T) {
	path := t.TempDir()
	if err := os.Mkdir(filepath.Join(path, "knurlos"), 0700); err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(path)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	m := t.TempDir()
	p := Plan{ID: "AAAAAAAAAAAAAAAAAAAAAAAAAA", Disks: []Disk{{ID: "one"}}}
	if ownedFolder(root, m, p, "vol") {
		t.Fatal("unrecognized file")
	}
	if err := rememberFolder(root, m, p, "vol"); err != nil {
		t.Fatal(err)
	}
	if !ownedFolder(root, m, p, "vol") {
		t.Fatal("not recognized")
	}
	if err := os.Rename(filepath.Join(path, "knurlos"), filepath.Join(path, "old")); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(path, "knurlos"), 0700); err != nil {
		t.Fatal(err)
	}
	if ownedFolder(root, m, p, "vol") {
		t.Fatal("replacement")
	}
}

func TestDegradedPreflight(t *testing.T) {
	for _, example := range []struct {
		members, checked     int
		profile, damaged, ok bool
	}{
		{2, 1, true, false, true}, {2, 0, true, false, false}, {3, 1, true, false, false}, {4, 3, false, false, false}, {2, 1, true, true, false}, {4, 3, true, false, true},
	} {
		if repairReady(example.members, example.checked, example.profile, example.damaged) != example.ok {
			t.Fatal(example)
		}
	}
}
func TestPortableSettingsSupported(t *testing.T) {
	if shouldSaveSettings("text") || shouldSaveSettings("") || !shouldSaveSettings("groups") {
		t.Fatal("unsupported key format")
	}
}
