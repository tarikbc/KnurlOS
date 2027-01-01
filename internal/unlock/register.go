package unlock

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/tarikbc/KnurlOS/internal/look"
)

// CheckRegistration runs the same physical membership checks as an unlock,
// before the new registration is allowed to replace the one on disk.
func CheckRegistration(ctx context.Context, cfg Config) (Plan, error) {
	volumes, stores, err := look.Volumes(ctx, "/")
	if err != nil {
		return Plan{}, ErrConfig
	}
	boot := look.BootState(ctx, "/")
	if !uuid.MatchString(boot.ID) {
		return Plan{}, ErrConfig
	}
	p, err := inspect("/", cfg, boot, volumes, stores)
	if err != nil || p.State != "open" || !p.Mounted || p.ReadOnly || p.Missing > 0 {
		return Plan{}, ErrConfig
	}
	return p, nil
}
func Activate(ctx context.Context, cfg Config) error {
	current, err := Discover(ctx, "/")
	if err != nil || current.State != "open" || current.proof != digest(cfg) {
		return ErrConfig
	}
	if reason := startTarget(ctx, current); reason != "" {
		return ErrConfig
	}
	return nil
}

// A legacy mirror receipt covers one missing disk only. A stronger receipt
// requires all three allocation classes on the complete, writable set.
func threeProfiles(root, id string) bool {
	for _, kind := range []string{"data", "metadata", "system"} {
		dir := filepath.Join(root, "sys/fs/btrfs", id, "allocation", kind)
		entries, err := os.ReadDir(dir)
		if err != nil {
			return false
		}
		found := false
		for _, entry := range entries {
			if !entry.IsDir() {
				continue
			}
			value, e := os.ReadFile(filepath.Join(dir, entry.Name(), "total_bytes"))
			if e != nil {
				return false
			}
			n, e := strconv.ParseUint(strings.TrimSpace(string(value)), 10, 64)
			if e != nil {
				return false
			}
			if n == 0 {
				continue
			}
			if entry.Name() != "raid1c3" {
				return false
			}
			found = true
		}
		if !found {
			return false
		}
	}
	return true
}
