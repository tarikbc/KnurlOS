package storage

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLayoutMatrix(t *testing.T) {
	for n := 1; n <= 4; n++ {
		var disks []Disk
		for i := range n {
			disks = append(disks, Disk{Physical: fmt.Sprint(i), Size: 2 << 30, Logical: 512, BlockSize: 4096, State: "blank"})
		}
		for k := 1; k <= 3; k++ {
			l, err := LayoutFor(disks, k)
			if k > n {
				if err == nil {
					t.Fatal(n, k)
				}
				continue
			}
			if err != nil || l.Tolerance != k-1 || l.Copies != k || l.Estimate != uint64(n)*(2<<30)/uint64(k) {
				t.Fatal(n, k, l, err)
			}
			if k == 1 && l.Data != "single" || n == 1 && l.Metadata != "dup" || k == 3 && l.Metadata != "raid1c3" {
				t.Fatal(l)
			}
		}
		if _, err := LayoutFor(append(disks, disks[0]), 2); err == nil {
			t.Fatal("duplicate physical disk")
		}
	}
	d := Disk{Physical: "x", Size: 2 << 30, Logical: 512, BlockSize: 4096}
	other := d
	other.Physical = "y"
	other.Size = 4 << 30
	m, err := LayoutFor([]Disk{d, other}, 2)
	if err != nil || m.Estimate != 2<<30 {
		t.Fatal(m, err)
	}
	if _, err := Create(t.Context(), Plan{}, nil, nil); err == nil {
		t.Fatal("missing operation")
	}
}
func TestProfileEvidence(t *testing.T) {
	dir := t.TempDir()
	for _, g := range []string{"system", "metadata", "data"} {
		if readProfiles(dir, Layout{Data: "raid1", Metadata: "raid1"}) {
			t.Fatal("incomplete")
		}
		d := filepath.Join(dir, g, "raid1")
		if err := os.MkdirAll(d, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(d, "total_bytes"), []byte("1024\n"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	layout := Layout{Data: "raid1", Metadata: "raid1"}
	if !readProfiles(dir, layout) {
		t.Fatal("all profiles")
	}
	for _, g := range []string{"data", "metadata", "system"} {
		d := filepath.Join(dir, g, "single")
		os.Mkdir(d, 0700)
		os.WriteFile(filepath.Join(d, "total_bytes"), []byte("4096"), 0600)
		if readProfiles(dir, layout) {
			t.Fatal("mixed profiles", g)
		}
		os.WriteFile(filepath.Join(d, "total_bytes"), []byte("0"), 0600)
		if !readProfiles(dir, layout) {
			t.Fatal("empty old profile")
		}
	}
}
func TestKeyRotation(t *testing.T) {
	for _, fault := range []string{"", "stage2", "verify1", "remove1", "refresh2", "check2"} {
		var steps []string
		e := rotate(t.Context(), 2, func(ctx context.Context, i int, step string) error {
			label := fmt.Sprintf("%s%d", step, i+1)
			steps = append(steps, label)
			if label == fault {
				return errors.New("cut")
			}
			return nil
		})
		if (e == nil) != (fault == "") {
			t.Fatal(fault, e)
		}
		all := strings.Join(steps, ",")
		if strings.Contains(all, "remove") && !strings.Contains(all, "verify1,verify2") {
			t.Fatal("retired a key early", all)
		}
		if e != nil && steps[len(steps)-1] != fault {
			t.Fatal("advanced after cut", steps)
		}
	}
}

func TestReadyMember(t *testing.T) {
	if got := readyMember([]int{2, 3}, func(n int) bool { return n == 3 }); got != 3 {
		t.Fatal("waiting for wrong drive", got)
	}
	if got := readyMember([]int{2, 3}, func(n int) bool { return false }); got != 0 {
		t.Fatal("no usable drive")
	}
}
