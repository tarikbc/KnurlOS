package storage

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/tarikbc/KnurlOS/internal/file"
	"github.com/tarikbc/KnurlOS/internal/unlock"
)

func init() {
	for _, op := range []string{"add", "replace", "convert", "rebuild"} {
		workers[op] = func(ctx context.Context, p Plan, r Request) error { _, err := Change(ctx, p, r.Secret); return err }
	}
}
func runLong(ctx context.Context, exe string, args ...string) error {
	cmd := exec.CommandContext(ctx, exe, args...)
	cmd.Env = []string{"LC_ALL=C", "PATH=/usr/sbin:/usr/bin:/sbin:/bin"}
	cmd.WaitDelay = 5 * time.Second
	if err := cmd.Run(); err != nil {
		return errors.New("copy_failed")
	}
	return nil
}

func convertLayout(ctx context.Context, l Layout) error {
	if err := beforeWrite(ctx, "balance", 0, 55); err != nil {
		return err
	}
	// Metadata conversion also acts on the system chunks. Never force a
	// profile drop except via the explicit, reviewed convert action.
	return runLong(ctx, btrfs, "balance", "start", "-f", "-dconvert="+l.Data+",soft", "-mconvert="+l.Metadata+",soft", unlock.MountPoint)
}
func currentSet(p unlock.Plan, inv Inventory) ([]Disk, int, error) {
	var set []Disk
	last, err := knownLayout(p.Config)
	for i, m := range p.Config.Members {
		id := slices.IndexFunc(inv.Disks, func(d Disk) bool {
			return d.State == "managed" && d.UUID == m.UUID && d.Serial == m.Serial && d.Number == m.Number
		})
		if id < 0 {
			if err != nil || p.Missing != 1 || p.Members[i].State != "missing" || last.Copies < 2 {
				return nil, 0, errBinding
			}
			set = append(set, Disk{ID: fmt.Sprintf("missing-%d", m.Number), Number: m.Number, State: "missing", Size: last.Members[i].Bytes})
		} else {
			set = append(set, inv.Disks[id])
		}
	}
	if p.Missing == 1 {
		if !p.Degraded || p.Mounted || err != nil {
			return nil, 0, errAttention
		}
		return set, last.Copies, nil
	}
	if p.State != "open" || p.ReadOnly || !matchesManaged(Plan{Disks: set}, p) {
		return nil, 0, errAttention
	}
	for i := 1; i <= 3; i++ {
		l, e := LayoutFor(set, i)
		if e == nil && profiles(p.Config.Filesystem, l) {
			return set, i, nil
		}
	}
	return nil, 0, errVerify
}

func replacementID(fs string) (string, error) {
	if !diskUUID.MatchString(fs) {
		return "", errBinding
	}
	dir := "/sys/fs/btrfs/" + fs + "/devinfo"
	entries, e := os.ReadDir(dir)
	if e != nil {
		return "", errBinding
	}
	found := ""
	for _, entry := range entries {
		n, err := strconv.ParseUint(entry.Name(), 10, 64)
		if err != nil || n == 0 {
			return "", errBinding
		}
		b, err := os.ReadFile(filepath.Join(dir, entry.Name(), "missing"))
		if err != nil {
			return "", errBinding
		}
		if strings.TrimSpace(string(b)) == "1" {
			if found != "" {
				return "", errBinding
			}
			found = entry.Name()
		}
	}
	if found == "" {
		return "", errBinding
	}
	return found, nil
}

// A repair can write only after the complete prior layout and the surviving
// members have both been verified. The temporary mount is private to the job.
func recoverSet(ctx context.Context, active unlock.Plan, set []Disk, pass []byte) (string, string, error) {
	first := ""
	for _, d := range set {
		if d.State == "missing" {
			continue
		}
		if !unused(mapped(d.Number)) {
			return "", "", errBinding
		}
		f, e := PinManaged(ctx, d)
		if e != nil {
			return "", "", e
		}
		if _, e = volumeTool(ctx, []*os.File{f}, pass, crypt, "open", "--type=luks2", "--tries=1", "--key-file=-", volumeFD, mapper(d.Number)); e != nil {
			f.Close()
			return "", "", errKey
		}
		f.Close()
		if first == "" {
			first = mapped(d.Number)
		}
	}
	if waitUdev(ctx) != nil || first == "" || emptyTarget() != nil {
		return "", "", errVerify
	}
	if err := os.MkdirAll(unlock.MountPoint, 0700); err != nil {
		return "", "", errAttention
	}
	if err := tool(ctx, "/usr/bin/mount", "-t", "btrfs", "-o", "ro,degraded,nologreplay,nodev,nosuid,noexec", first, unlock.MountPoint); err != nil {
		return "", "", errVerify
	}
	got, e := unlock.Discover(ctx, "/")
	if e != nil || !got.Mounted || !got.ReadOnly || got.Config.Filesystem != active.Config.Filesystem || got.Missing != 1 {
		return "", "", errVerify
	}
	id, e := replacementID(got.Config.Filesystem)
	if e != nil {
		return "", "", e
	}
	return first, id, nil
}
func Change(ctx context.Context, p Plan, pass []byte) (Receipt, error) {
	if ctx.Value(stepKey{}) == nil {
		return Receipt{}, errBad
	}
	active, err := unlock.Discover(ctx, "/")
	if err != nil || len(active.Members) < 1 || active.Missing > 1 {
		return Receipt{}, errBinding
	}
	inv, err := Scan(ctx, "/")
	if err != nil || inv.Revision != p.Intent.Revision {
		return Receipt{}, errChanged
	}
	raw, err := os.ReadFile(configPath)
	if err != nil {
		return Receipt{}, errBinding
	}
	cfg := active.Config
	set, copies, err := currentSet(active, inv)
	if err != nil {
		return Receipt{}, err
	}
	change, err := changePlan(p, set, copies)
	if err != nil {
		return Receipt{}, err
	}
	action := p.Intent.Action
	if active.Missing > 0 && action != "replace" && action != "rebuild" {
		return Receipt{}, errAttention
	}
	if active.Missing == 0 && action == "rebuild" {
		return Receipt{}, errSelection
	}
	if rootDirs() != nil {
		return Receipt{}, errJournal
	}
	var newDev *os.File
	if action == "replace" || action == "add" {
		d := p.Disks[0]
		if len(pass) < 1 || active.Config.Recovery != "groups" {
			return Receipt{}, errBad
		}
		newDev, err = Pin(d)
		if err != nil {
			return Receipt{}, err
		}
		defer newDev.Close()
	}
	var first, old string
	if active.Missing == 1 {
		if len(pass) == 0 || !active.Degraded {
			return Receipt{}, errAttention
		}
		for _, m := range cfg.Members {
			if !unused(mapped(m.Number)) {
				return Receipt{}, errBinding
			}
		}
		published := false
		defer func() {
			if !published {
				closeMappings(active.Config.Members)
			}
		}()
		first, old, err = recoverSet(ctx, active, set, pass)
		if err != nil {
			return Receipt{}, err
		}
		defer func() {
			if first != "" {
				_ = tool(context.Background(), "/usr/bin/umount", unlock.MountPoint)
			}
		}()
		// Keep the survivors open once this job mounts the final verified set.
		defer func() {
			if first == "" {
				published = true
			}
		}()
	} else if action == "replace" {
		old = mapped(cfg.Members[change.Index].Number)
	}
	if err = checkCapacity(ctx, cfg.Filesystem, change.Layout); err != nil {
		return Receipt{}, err
	}
	var fresh unlock.Identity
	if newDev != nil {
		paper, e := currentKey()
		if e != nil {
			return Receipt{}, e
		}
		defer clear(paper)
		if bytes.Equal(paper, pass) {
			return Receipt{}, errBad
		}
		for _, d := range set {
			if d.State == "missing" {
				continue
			}
			real := slices.IndexFunc(inv.Disks, func(x Disk) bool { return x.ID == d.ID })
			if real < 0 {
				return Receipt{}, errBinding
			}
			if first != "" {
				freshInventory, e := Scan(ctx, "/")
				if e != nil {
					return Receipt{}, e
				}
				i := slices.IndexFunc(freshInventory.Disks, func(v Disk) bool {
					return v.ID == d.ID && v.UUID == d.UUID && v.MajorMinor == d.MajorMinor && v.DiskSeq == d.DiskSeq
				})
				if i < 0 {
					return Receipt{}, errBinding
				}
				d = freshInventory.Disks[i]
			}
			f, e := PinManaged(ctx, d)
			if e != nil {
				return Receipt{}, e
			}
			e = verifyKey(ctx, f, pass, -1)
			f.Close()
			if e != nil {
				return Receipt{}, e
			}
		}
		fresh, err = openNew(ctx, p.Disks[0], newDev, pass, paper, 10)
		if err != nil {
			return Receipt{}, err
		}
		clear(pass)
	}
	if first != "" {
		if err = beforeWrite(ctx, "repair", 0, 30); err != nil {
			return Receipt{}, err
		}
		if tool(ctx, "/usr/bin/umount", unlock.MountPoint) != nil || tool(ctx, "/usr/bin/mount", "-t", "btrfs", "-o", "rw,degraded,nodev,nosuid,noatime", first, unlock.MountPoint) != nil {
			return Receipt{}, errVerify
		}
		if got, e := replacementID(cfg.Filesystem); e != nil || got != old {
			return Receipt{}, errBinding
		}
	}
	if err = beforeWrite(ctx, action, fresh.Number, 35); err != nil {
		return Receipt{}, err
	}
	// A previous mirror receipt must never survive a layout transition.
	if file.Save("/var/lib/knurlos-open/mirror", nil) != nil {
		return Receipt{}, errJournal
	}
	switch action {
	case "replace":
		if !mappingMatches(fresh) {
			return Receipt{}, errBinding
		}
		if err = runLong(ctx, btrfs, "replace", "start", "-B", old, mapped(fresh.Number), unlock.MountPoint); err != nil {
			return Receipt{}, err
		}
		if first == "" {
			if err = refreshMapping(ctx, fresh, cfg.Filesystem); err != nil {
				return Receipt{}, err
			}
			closeMappings([]unlock.Identity{cfg.Members[change.Index]})
		}
		cfg.Members[change.Index] = fresh
	case "add":
		if !mappingMatches(fresh) {
			return Receipt{}, errBinding
		}
		if err = runLong(ctx, btrfs, "device", "add", mapped(fresh.Number), unlock.MountPoint); err != nil {
			return Receipt{}, err
		}
		cfg.Members = append(cfg.Members, fresh)
		if err = convertLayout(ctx, change.Layout); err != nil {
			return Receipt{}, err
		}
	case "convert":
		if err = convertLayout(ctx, change.Layout); err != nil {
			return Receipt{}, err
		}
	case "rebuild":
		if err = runLong(ctx, btrfs, "device", "remove", old, unlock.MountPoint); err != nil {
			return Receipt{}, err
		}
		cfg.Members = slices.Delete(cfg.Members, change.Index, change.Index+1)
	default:
		return Receipt{}, errBad
	}
	if err = checkpoint(ctx, "verifying", "profiles", 0, 92); err != nil {
		return Receipt{}, err
	}
	if fresh.Number > 0 {
		if err = refreshMapping(ctx, fresh, cfg.Filesystem); err != nil {
			return Receipt{}, err
		}
	}
	if waitUdev(ctx) != nil || tool(ctx, btrfs, "filesystem", "sync", unlock.MountPoint) != nil {
		return Receipt{}, errVerify
	}
	if !profiles(cfg.Filesystem, change.Layout) {
		return Receipt{}, errors.New("profile_mismatch")
	}
	if first != "" {
		if tool(ctx, "/usr/bin/umount", unlock.MountPoint) != nil {
			return Receipt{}, errVerify
		}
		if tool(ctx, "/usr/bin/systemd-mount", "--no-ask-password", "--collect", "--type=btrfs", "--options=noatime,nodev,nosuid,x-systemd.device-bound=no", first, unlock.MountPoint) != nil {
			return Receipt{}, errVerify
		}
		first = ""
	}
	slices.SortFunc(cfg.Members, func(a, b unlock.Identity) int { return a.Number - b.Number })
	if err = storeEvidence(ctx, cfg, change.Layout); err != nil {
		return Receipt{}, err
	}
	if err = register(ctx, cfg, raw); err != nil {
		return Receipt{}, err
	}
	if err = recordLayout(ctx, cfg, change.Layout); err != nil {
		return Receipt{}, err
	}
	if snapshot != nil {
		if err = snapshot(ctx, p); err != nil {
			return Receipt{}, err
		}
	}
	return ctx.Value(stepKey{}).(*operation).current, nil
}
func checkCapacity(ctx context.Context, fs string, l Layout) error {
	for _, s := range mustStores(ctx) {
		if s.Path != unlock.MountPoint || s.ID != fs {
			continue
		}
		if s.Work != "" || s.Problem != "" || s.Lost || s.Used >= l.Estimate || l.Estimate-s.Used < 128<<20 {
			return errors.New("no_space")
		}
		return nil
	}
	return errVerify
}

// A mapped device may stay open throughout an add. In that case udev never
// gets the close event that normally publishes the new Btrfs signature.
// Notify only the already verified device-mapper node. The storage worker
// keeps /sys read-only. No device path comes from the request.
func refreshMapping(ctx context.Context, m unlock.Identity, fs string) error {
	if !mappingMatches(m) || !diskUUID.MatchString(fs) {
		return errBinding
	}
	real, err := filepath.EvalSymlinks(mapped(m.Number))
	if err != nil {
		return errBinding
	}
	kernel := filepath.Base(real)
	if !strings.HasPrefix(kernel, "dm-") {
		return errBinding
	}
	if _, err := strconv.ParseUint(strings.TrimPrefix(kernel, "dm-"), 10, 32); err != nil {
		return errBinding
	}
	read := func() bool {
		out, err := volumeTool(ctx, nil, nil, "/usr/bin/udevadm", "info", "--query=property", "--name", real)
		return err == nil && strings.Contains("\n"+string(out)+"\n", "\nID_FS_UUID="+fs+"\n") && mappingMatches(m)
	}
	if read() {
		return nil
	}
	if err = tool(ctx, "/usr/bin/systemd-run", "--quiet", "--collect", "--wait", "--property=RuntimeMaxSec=15s", "--property=PrivateNetwork=yes", "/usr/bin/udevadm", "trigger", "--action=change", "--settle", "/sys/block/"+kernel); err != nil {
		return errors.New("refresh_failed")
	}
	if !read() {
		return errors.New("identity_pending")
	}
	return nil
}
