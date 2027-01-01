package storage

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"syscall"
	"time"

	"github.com/tarikbc/KnurlOS/internal/file"
	"github.com/tarikbc/KnurlOS/internal/unlock"
	"golang.org/x/sys/unix"
)

const ownerMarker = stateDir + "/owner-name"

// SaveSettings runs after verified registration and from the awake maintenance
// window. A timer has no session, so use only the last local owner's marker.
func SaveSettings(ctx context.Context, p Plan) error {
	active, err := verifiedOpen(ctx)
	if err != nil || !trustedDir(systemFolder) || active.Config.Recovery != "groups" {
		return errSettings
	}
	inv, err := Scan(ctx, "/")
	if err != nil {
		return err
	}
	var disks []Disk
	for _, d := range inv.Disks {
		if d.State == "managed" {
			disks = append(disks, d)
		}
	}
	if !matchesManaged(Plan{Disks: disks}, active) {
		return errBinding
	}
	owner := p.OwnerName
	if p.Actor == 0 {
		b, err := os.ReadFile(ownerMarker)
		if err != nil {
			return errSettings
		}
		owner = string(b)
	}
	s := portableSettings{SyncWrites: active.Config.SyncWrites, Version: 1, Owner: owner, At: time.Now().UTC(), Filesystem: active.Config.Filesystem, Members: active.Config.Members, Recovery: active.Config.Recovery}
	data, err := json.Marshal(s)
	if err != nil {
		return errSettings
	}
	if _, err := decodeSettings(data, s.Filesystem, disks); err != nil {
		return err
	}
	root, err := os.OpenRoot(unlock.MountPoint)
	if err != nil {
		return errSettings
	}
	defer root.Close()
	if _, err := readSnapshot(root); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if p.Actor > 0 && file.Save(ownerMarker, []byte(owner)) != nil {
		return errJournal
	}
	if ctx.Err() != nil || file.Save(systemFolder+"/settings.json", data) != nil {
		return errJournal
	}
	saved, err := readSnapshot(root)
	if err != nil || string(saved) != string(data) {
		return errSettings
	}
	return nil
}

func readSnapshot(root *os.Root) ([]byte, error) {
	dir, err := root.Lstat("system")
	if err != nil {
		return nil, err
	}
	if !dir.IsDir() || dir.Mode().Perm()&0022 != 0 || dir.Sys().(*syscall.Stat_t).Uid != 0 {
		return nil, errSettings
	}
	system, err := root.OpenRoot("system")
	if err != nil {
		return nil, errSettings
	}
	defer system.Close()
	st, err := system.Lstat("settings.json")
	if err != nil {
		return nil, err
	}
	if !st.Mode().IsRegular() || st.Mode().Perm() != 0600 || st.Size() > 32768 || st.Sys().(*syscall.Stat_t).Uid != 0 || st.Sys().(*syscall.Stat_t).Nlink != 1 {
		return nil, errSettings
	}
	f, err := system.OpenFile("settings.json", unix.O_RDONLY|unix.O_NONBLOCK|unix.O_NOFOLLOW, 0)
	if err != nil {
		return nil, errSettings
	}
	defer f.Close()
	check, err := f.Stat()
	if err != nil || !os.SameFile(st, check) {
		return nil, errSettings
	}
	return io.ReadAll(io.LimitReader(f, 32769))
}

func settingsReviewPath(p Plan) string {
	return filepath.Join(runtimePath, "settings-"+identity(p.Actor, p.Intent.Revision, p.Intent.IDs))
}

func reviewSnapshot(root *os.Root, p Plan, filesystem string) (*RestoreReview, error) {
	data, err := readSnapshot(root)
	if errors.Is(err, os.ErrNotExist) && p.Intent.Action != "restore" && len(p.Disks) == 1 {
		return nil, nil
	}
	if err != nil {
		return nil, errSettings
	}
	s, err := decodeSettings(data, filesystem, p.Disks)
	if err != nil {
		return nil, err
	}
	path := settingsReviewPath(p)
	if p.Intent.Action == "preview" {
		if file.Save(path, data) != nil {
			return nil, errJournal
		}
	} else {
		prior, err := os.ReadFile(path)
		if err != nil || string(prior) != string(data) {
			return nil, errBinding
		}
	}
	review := s.review()
	return &review, nil
}

func reviewedSnapshot(ctx context.Context, p Plan) (portableSettings, error) {
	if p.Actor < 1 || ctx.Err() != nil || time.Now().After(p.Expires) {
		return portableSettings{}, errBinding
	}
	path := settingsReviewPath(p)
	st, err := os.Lstat(path)
	if err != nil || !st.Mode().IsRegular() || st.Mode().Perm() != 0600 || st.Size() > 32768 || time.Since(st.ModTime()) > 15*time.Minute {
		return portableSettings{}, errSettings
	}
	data, err := os.ReadFile(path)
	var s portableSettings
	if err != nil || json.Unmarshal(data, &s) != nil {
		return portableSettings{}, errSettings
	}
	return decodeSettings(data, s.Filesystem, p.Disks)
}

func InspectSettings(ctx context.Context, p Plan) (RestoreReview, error) {
	s, err := reviewedSnapshot(ctx, p)
	if err != nil {
		return RestoreReview{}, err
	}
	return s.review(), nil
}

func restore(ctx context.Context, p Plan, r Request) error {
	if !validDisplayName(p.OwnerName) || len(r.Secret) == 0 || !unused(configPath) || rootDirs() != nil || emptyTarget() != nil {
		return errSelection
	}
	old, err := reviewedSnapshot(ctx, p)
	if err != nil {
		return err
	}
	preview, err := volumeWorker(ctx, p, r.Secret)
	if err != nil {
		return err
	}
	if preview.Restore == nil || *preview.Restore != old.review() {
		return errSettings
	}
	inv, err := Scan(ctx, "/")
	if err != nil || inv.Revision != p.Intent.Revision {
		return errBinding
	}
	for _, d := range p.Disks {
		f, err := Pin(d)
		if err != nil {
			return err
		}
		defer f.Close()
		if err := verifyKey(ctx, f, r.Secret, -1); err != nil {
			return err
		}
		if err := beforeWrite(ctx, "backup", d.Number, 45); err != nil {
			return err
		}
		if err := saveHeader(ctx, f, d.UUID); err != nil {
			return err
		}
	}
	cfg := unlock.Config{SyncWrites: old.SyncWrites, Filesystem: old.Filesystem, Members: old.Members, Recovery: old.Recovery}
	data, err := json.Marshal(cfg)
	if err != nil {
		return errSettings
	}
	if err := beforeWrite(ctx, "register", 0, 90); err != nil {
		return err
	}
	// Do not replace a manual registration or activate an imported service.
	dir := filepath.Dir(configPath)
	temp := filepath.Join(dir, ".restore-"+p.ID)
	if file.Save(temp, data) != nil {
		return errJournal
	}
	defer os.Remove(temp)
	if os.Link(temp, configPath) != nil {
		return errBinding
	}
	parent, err := os.Open(dir)
	if err != nil {
		return errJournal
	}
	defer parent.Close()
	if parent.Sync() != nil || file.Save(ownerMarker, []byte(p.OwnerName)) != nil {
		return errJournal
	}
	if err := recordLayout(ctx, cfg, Layout{Copies: preview.VerifiedCopies}); err != nil {
		return err
	}
	if err := checkpoint(ctx, "verifying", "register", 0, 98); err != nil {
		return err
	}
	current, err := unlock.Discover(ctx, "/")
	if err != nil || current.State != "closed" || current.Missing != 0 || len(current.Config.Units) != 0 || current.Config.Filesystem != cfg.Filesystem {
		return errBinding
	}
	return nil
}
