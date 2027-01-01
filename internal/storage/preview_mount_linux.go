package storage

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"

	"github.com/tarikbc/KnurlOS/internal/file"
	"golang.org/x/sys/unix"
)

func inspectVolume(ctx context.Context, r volumeRequest, secret []byte, approve func() error) (PreviewResult, error) {
	var result PreviewResult
	if r.Intent.Action != "preview" && r.Intent.Action != "keep" && r.Intent.Action != "restore" {
		return result, errBad
	}
	inv, err := Scan(ctx, "/")
	if err != nil {
		return result, err
	}
	plan, err := Prepare(inv, r.Intent)
	if err != nil {
		return result, err
	}
	plan.ID, plan.Actor, plan.Expires = r.ID, r.Actor, r.Expires
	var files []*os.File
	for _, d := range plan.Disks {
		f, err := Pin(d)
		if err != nil {
			return result, err
		}
		defer f.Close()
		files = append(files, f)
	}
	var manifest keepManifest
	var sig signature
	err = mountLayer(ctx, plan, files, secret, false, func(root *os.Root, current signature) error {
		sig = current
		if sig.kind == "blank" {
			result = PreviewResult{Format: "blank", Features: []string{"create"}, Warnings: []string{"candidate"}, Folders: []Folder{}}
			return nil
		}
		result, err = listFolders(root, sig.kind, sig.uuid)
		if err != nil {
			return err
		}
		if slices.Contains(result.Warnings, "collision") && ownedFolder(root, stateDir, plan, sig.uuid) {
			result.Warnings = slices.DeleteFunc(result.Warnings, func(w string) bool { return w == "collision" })
			result.Features = []string{"kept"}
			if r.Intent.Action == "keep" {
				return errCollision
			}
		}
		if plan.Disks[0].State == "encrypted" && sig.kind == "btrfs" {
			result.Restore, err = reviewSnapshot(root, plan, sig.uuid)
			if err != nil {
				return err
			}
		}
		if result.Restore != nil {
			result.Features = []string{"restore"}
			for k := 1; k <= 3; k++ {
				l, e := LayoutFor(plan.Disks, k)
				if e == nil && profiles(sig.uuid, l) {
					result.VerifiedCopies = k
					break
				}
			}
			if result.VerifiedCopies == 0 {
				return errVerify
			}
			if r.Intent.Action == "restore" {
				system, err := root.OpenRoot("system")
				if err != nil {
					return errSettings
				}
				defer system.Close()
				paper, err := recoveryBytes(system)
				if err != nil {
					return err
				}
				defer clear(paper)
				if bytes.Equal(secret, paper) {
					return errKey
				}
				for i, f := range files {
					if !blockMatches(f, plan.Disks[i]) || verifyKey(ctx, f, paper, -1) != nil {
						return errors.New("recovery_failed")
					}
				}
			}
		}
		if r.Intent.Action == "keep" {
			if result.Restore != nil {
				return errUnsupported
			}
			manifest, err = prepareKeep(root, result, sig.uuid, plan)
		}
		return err
	})
	if err != nil {
		return PreviewResult{}, err
	}
	if ctx.Err() != nil {
		return PreviewResult{}, errVolume
	}
	for i, d := range plan.Disks {
		if !sameBlock(ctx, d, files[i]) {
			return PreviewResult{}, errors.New("stale_after_preview")
		}
	}
	d := plan.Disks[0]
	if result.Format == "blank" {
		if file.Save(filepath.Join(runtimePath, "blank-"+d.ID), []byte(d.binding)) != nil {
			return PreviewResult{}, errJournal
		}
		return result, nil
	}
	// Bind Keep to an actual preview of this volume and these folder identities.
	// Persist no file names, keys or user content on the system disk.
	path := filepath.Join(runtimePath, "preview-"+identity(plan.Actor, plan.Intent.IDs))
	proof := identity(plan.Intent.Revision, sig.kind, sig.uuid, result)
	if r.Intent.Action == "preview" {
		if d.State == "kept" && len(plan.Disks) == 1 && len(result.Warnings) == 0 && result.Restore == nil {
			if err := markPreview(runtimePath, plan, d); err != nil {
				return PreviewResult{}, errJournal
			}
		}
		if file.Save(path, []byte(proof)) != nil {
			return PreviewResult{}, errJournal
		}
		return result, nil
	}
	saved, err := os.ReadFile(path)
	if err != nil || string(saved) != proof {
		return PreviewResult{}, errBinding
	}
	if r.Intent.Action == "restore" {
		if result.Restore == nil {
			return PreviewResult{}, errSettings
		}
		return result, nil
	}
	if err := manifest.save(); err != nil {
		return PreviewResult{}, err
	}
	if err := approve(); err != nil {
		return PreviewResult{}, err
	}
	err = mountLayer(ctx, plan, files, secret, true, func(root *os.Root, current signature) error {
		if current != sig {
			return errBinding
		}
		if err := manifest.apply(ctx, root); err != nil {
			return err
		}
		return rememberFolder(root, stateDir, plan, sig.uuid)
	})
	if err != nil {
		return PreviewResult{}, err
	}
	return result, nil
}

func mountLayer(ctx context.Context, p Plan, files []*os.File, secret []byte, write bool, visit func(*os.Root, signature) error) (result error) {
	if ctx.Err() != nil {
		return errVolume
	}
	for i, d := range p.Disks {
		if !sameBlock(ctx, d, files[i]) {
			return errors.New("stale_before_mount")
		}
	}
	layer, err := openLayer(ctx, p, files, secret, write)
	if err != nil {
		return err
	}
	defer func() {
		if layer.release() != nil {
			result = errAttention
		}
	}()
	if layer.kind == "blank" {
		if write || p.Intent.Action != "preview" {
			return errBinding
		}
		return visit(nil, layer.signature)
	}
	path, err := os.MkdirTemp(runtimePath, "inspect-")
	if err != nil {
		return errVolume
	}
	defer os.Remove(path)
	flags := uintptr(unix.MS_NOEXEC | unix.MS_NOSUID | unix.MS_NODEV | unix.MS_NOATIME)
	options := ""
	if !write {
		flags |= unix.MS_RDONLY
		opts, err := previewOptions(layer.kind)
		if err != nil {
			return err
		}
		options = opts[strings.LastIndexByte(opts, ',')+1:]
	}
	for i, d := range p.Disks {
		if !blockMatches(files[i], d) {
			return errBinding
		}
	}
	if ctx.Err() != nil {
		return errVolume
	}
	device := fmt.Sprintf("/proc/self/fd/%d", layer.file.Fd())
	if unix.Mount(device, path, layer.kind, flags, options) != nil {
		return errors.New("mount_failed")
	}
	defer func() {
		if unix.Unmount(path, 0) != nil {
			result = errAttention
		}
	}()
	root, err := os.OpenRoot(path)
	if err != nil {
		return errVolume
	}
	defer root.Close()
	info, err := root.Stat(".")
	if err != nil {
		return errVolume
	}
	var st unix.Stat_t
	var fs unix.Statfs_t
	if unix.Fstat(int(layer.file.Fd()), &st) != nil || unix.Statfs(path, &fs) != nil || (fs.Flags&unix.ST_RDONLY != 0) == write {
		return errors.New("mount_flags")
	}
	if layer.kind == "btrfs" {
		if !btrfsMountMatches(layer) {
			return errBinding
		}
	} else if info.Sys().(*syscall.Stat_t).Dev != st.Rdev {
		return errors.New("mount_number")
	}
	return visit(root, layer.signature)
}

func btrfsMountMatches(layer volumeLayer) bool {
	files := layer.members
	if len(files) == 0 {
		files = []*os.File{layer.file}
	}
	dir := "/sys/fs/btrfs/" + layer.uuid + "/devices"
	members, err := os.ReadDir(dir)
	if err != nil || len(members) != len(files) {
		return false
	}
	expected := map[string]bool{}
	for _, f := range files {
		var st unix.Stat_t
		if unix.Fstat(int(f.Fd()), &st) != nil {
			return false
		}
		expected[fmt.Sprintf("%d:%d", unix.Major(st.Rdev), unix.Minor(st.Rdev))] = true
	}
	for _, member := range members {
		dev, err := os.ReadFile(filepath.Join(dir, member.Name(), "dev"))
		key := strings.TrimSpace(string(dev))
		if err != nil || !expected[key] {
			return false
		}
		delete(expected, key)
	}
	return len(expected) == 0
}
