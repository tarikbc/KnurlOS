package storage

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

type Layout struct {
	Copies, Tolerance int
	Data, Metadata    string
	Estimate          uint64
}

func LayoutFor(disks []Disk, copies int) (Layout, error) {
	var l Layout
	if copies < 1 || copies > 3 || copies > len(disks) || len(disks) > 64 {
		return l, errSelection
	}
	seen := map[string]bool{}
	var sizes []uint64
	var total uint64
	for _, d := range disks {
		if seen[d.Physical] || d.Physical == "" || d.Size < 1<<30 || d.Logical != 512 && d.Logical != 4096 || d.BlockSize > 4096 || d.Size%4096 != 0 || d.Size > ^uint64(0)-total {
			return l, errSelection
		}
		seen[d.Physical] = true
		sizes = append(sizes, d.Size)
		total += d.Size
	}
	// The largest disks cannot provide the other copies of their own data.
	// This is an upper bound before LUKS, metadata and chunk overhead.
	slices.Sort(sizes)
	l.Estimate = total / uint64(copies)
	for k := 1; k < copies; k++ {
		total -= sizes[len(sizes)-k]
		l.Estimate = min(l.Estimate, total/uint64(copies-k))
	}
	l.Copies, l.Tolerance = copies, copies-1
	l.Data = []string{"", "single", "raid1", "raid1c3"}[copies]
	l.Metadata = "raid1"
	if len(disks) == 1 {
		l.Metadata = "dup"
	} else if copies == 3 {
		l.Metadata = "raid1c3"
	}
	return l, nil
}
func readProfiles(dir string, l Layout) bool {
	for _, g := range []string{"data", "metadata", "system", "mixed"} {
		files, err := os.ReadDir(filepath.Join(dir, g))
		if g == "mixed" && errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return false
		}
		want := l.Metadata
		if g == "data" {
			want = l.Data
		}
		found := false
		for _, f := range files {
			if !f.IsDir() {
				continue
			}
			b, err := os.ReadFile(filepath.Join(dir, g, f.Name(), "total_bytes"))
			if err != nil {
				return false
			}
			n, err := strconv.ParseUint(strings.TrimSpace(string(b)), 10, 64)
			if err != nil {
				return false
			}
			if n == 0 {
				continue
			}
			if g == "mixed" || f.Name() != want {
				return false
			}
			found = true
		}
		if g != "mixed" && !found {
			return false
		}
	}
	return true
}
func profiles(fs string, l Layout) bool {
	return diskUUID.MatchString(fs) && readProfiles("/sys/fs/btrfs/"+fs+"/allocation", l)
}

func rotate(ctx context.Context, n int, do func(context.Context, int, string) error) error {
	if n < 1 {
		return errSelection
	}
	for _, step := range []string{"stage", "verify", "remove", "refresh", "check"} {
		for i := range n {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if err := do(ctx, i, step); err != nil {
				return err
			}
		}
	}
	return nil
}
func mapper(number int) string { return fmt.Sprintf("knurl-%d", number) }
func mapped(number int) string { return "/dev/mapper/" + mapper(number) }

func Create(ctx context.Context, p Plan, pass, paper []byte) (Receipt, error) {
	if ctx.Value(stepKey{}) == nil || p.Intent.Action != "create" || len(pass) == 0 || len(pass) > 1024 || !validPaper(paper) || string(pass) == string(paper) {
		return Receipt{}, errBad
	}
	layout, err := LayoutFor(p.Disks, p.Intent.Copies)
	if err != nil {
		return Receipt{}, err
	}
	for _, d := range p.Disks {
		if d.State != "blank" && d.State != "kept" {
			return Receipt{}, errSelection
		}
	}
	if err := createPlatform(ctx, p, pass, paper, layout); err != nil {
		return Receipt{}, err
	}
	return ctx.Value(stepKey{}).(*operation).current, nil
}

func readyMember(numbers []int, ready func(int) bool) int {
	for _, number := range numbers {
		if number > 0 && ready(number) {
			return number
		}
	}
	return 0
}
