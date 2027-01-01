package storage

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestPreviewNoReplay(t *testing.T) {
	for format, option := range map[string]string{"ext4": "noload", "btrfs": "nologreplay", "xfs": "norecovery"} {
		opts, err := previewOptions(format)
		if err != nil {
			t.Fatal(err)
		}
		for _, flag := range []string{"ro", option, "nodev", "nosuid", "noexec", "noatime"} {
			if !slices.Contains(strings.Split(opts, ","), flag) {
				t.Fatalf("unsafe options %s", opts)
			}
		}
	}
	if _, err := previewOptions("zfs_member"); err == nil {
		t.Fatal("unsafe format")
	}
	header := make([]byte, 2048)
	for _, v := range []struct {
		state uint16
		flags uint32
		valid bool
	}{{1, 0, true}, {0, 0, false}, {3, 0, false}, {1, 4, false}, {1, 8, false}} {
		binary.LittleEndian.PutUint16(header[1080:], 0xef53)
		binary.LittleEndian.PutUint16(header[1082:], v.state)
		binary.LittleEndian.PutUint32(header[1120:], v.flags)
		if ext4Clean(bytes.NewReader(header)) != v.valid {
			t.Fatal(v)
		}
	}
	if ext4Clean(bytes.NewReader(header[:1081])) {
		t.Fatal("truncated superblock")
	}
}

func TestPreviewHostileNames(t *testing.T) {
	dir := t.TempDir()
	for _, n := range []string{"Photos", "<img onerror=alert(1)>", "bad\nname", "spoof\u202E"} {
		if err := os.Mkdir(filepath.Join(dir, n), 0700); err != nil {
			t.Fatal(err)
		}
	}
	for _, n := range []string{"knurlos", "other"} {
		if err := os.Symlink(t.TempDir(), filepath.Join(dir, n)); err != nil {
			t.Fatal(err)
		}
	}
	diskFile(t, dir, "ordinary", "contents")
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	result, err := listFolders(root, "ext4", sampleUUID)
	if err != nil || len(result.Folders) != 4 || !slices.Contains(result.Warnings, "collision") {
		t.Fatal(result, err)
	}
	for _, f := range result.Folders {
		if strings.ContainsAny(f.Name, "\n\u202e") || !opaqueID.MatchString(f.ID) {
			t.Fatal(f)
		}
	}
	data, _ := json.Marshal(result)
	if bytes.Contains(data, []byte("<img")) || bytes.Contains(data, []byte(dir)) {
		t.Fatalf("unsafe response %s", data)
	}
	next, err := listFolders(root, "ext4", sampleUUID)
	if err != nil || !slices.Equal(result.Folders, next.Folders) {
		t.Fatal("unstable identity")
	}
}

func TestPreviewBlankCandidate(t *testing.T) {
	raw := make([]byte, 8<<20)
	if !zeroSamples(bytes.NewReader(raw), uint64(len(raw))) {
		t.Fatal("candidate")
	}
	for _, offset := range []int{1, len(raw) / 2, len(raw) - 1} {
		raw[offset] = 1
		if zeroSamples(bytes.NewReader(raw), uint64(len(raw))) {
			t.Fatalf("data at %d", offset)
		}
		raw[offset] = 0
	}
	if zeroSamples(bytes.NewReader(raw[:1024]), uint64(len(raw))) {
		t.Fatal("read failure")
	}
}

func TestPreviewMultipleEncrypted(t *testing.T) {
	inv := Inventory{Revision: "rev", Disks: []Disk{
		{ID: "one", Physical: "a", Format: "crypto_LUKS", State: "encrypted"},
		{ID: "two", Physical: "b", Format: "crypto_LUKS", State: "encrypted"},
		{ID: "plain", Physical: "c", Format: "ext4", State: "kept"},
	}}
	in := Intent{Action: "preview", Revision: "rev", IDs: []string{"one", "two"}}
	if _, err := Prepare(inv, in); err != nil {
		t.Fatal(err)
	}
	in.IDs = []string{"one", "plain"}
	if _, err := Prepare(inv, in); err == nil {
		t.Fatal("mixed layers")
	}
}
