package storage

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strings"

	"github.com/tarikbc/KnurlOS/internal/look"
	"github.com/tarikbc/KnurlOS/internal/unlock"
	"golang.org/x/sys/unix"
)

func init() {
	snapshot = SaveSettings
	migrateData = copyMigration
	workers["restore"] = restore
	workers["migrate"] = func(ctx context.Context, p Plan, r Request) error {
		_, err := Migrate(context.WithValue(ctx, migrationKey{}, &transfer{pass: r.Secret, paper: r.Paper}), p)
		return err
	}
	observations = append(observations, func(_ context.Context, _ Inventory, s *Summary) {
		if !s.Managed && unused(configPath) {
			s.Actions = append(s.Actions, "restore", "migrate")
		}
	})
}

type migrationKey struct{}
type transfer struct {
	source      Disk
	pass, paper []byte
	channel     *os.File
	decoder     *json.Decoder
	manifest    migrationManifest
}

// Migrate keeps the source in a private, read-only namespace for the entire
// operation. Only the parent can create storage or activate its services.
func Migrate(ctx context.Context, p Plan) (Receipt, error) {
	t, _ := ctx.Value(migrationKey{}).(*transfer)
	if t == nil || ctx.Value(stepKey{}) == nil || p.Intent.Action != "migrate" || len(t.pass) < 12 || !validPaper(t.paper) || bytes.Equal(t.pass, t.paper) {
		return Receipt{}, errBad
	}
	inv, err := Scan(ctx, "/")
	if err != nil || inv.Revision != p.Intent.Revision {
		return Receipt{}, errBinding
	}
	t.source, err = migrationSource(inv, p)
	if err != nil {
		return Receipt{}, err
	}
	if err := checkpoint(ctx, "running", "source", 0, 1); err != nil {
		return Receipt{}, err
	}
	if _, err := volumeWorker(ctx, p, nil); err != nil {
		return Receipt{}, err
	}
	return ctx.Value(stepKey{}).(*operation).current, nil
}

// A volume socket has exactly one reader at each end. The source process
// blocks until the parent sends a verified destination directory descriptor.
func startMigration(ctx context.Context, p Plan, pipe *os.File, decoder *json.Decoder, m migrationManifest) error {
	t, _ := ctx.Value(migrationKey{}).(*transfer)
	if t == nil || m.Digest == "" || ctx.Err() != nil {
		return errBinding
	}
	// The job consumed its short-lived approval at launch. Measuring a large
	// source may take hours. Reacquire its identity before creating any layout.
	if !kernelName.MatchString(t.source.Device) || t.source.binding == "" {
		return errBinding
	}
	f, err := os.OpenFile("/dev/"+t.source.Device, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if err != nil {
		return errBinding
	}
	defer f.Close()
	if !migrationMounted(ctx, t.source, f) {
		return errBinding
	}
	t.channel, t.decoder, t.manifest = pipe, decoder, m
	layout, err := LayoutFor(p.Disks, p.Intent.Copies)
	if err != nil {
		return err
	}
	if layout.Estimate <= 256<<20 || m.Bytes > layout.Estimate-(256<<20) {
		return errors.New("space")
	}
	return createPlatform(ctx, p, t.pass, t.paper, layout)
}

func copyMigration(ctx context.Context, p Plan, cfg unlock.Config) error {
	t, _ := ctx.Value(migrationKey{}).(*transfer)
	if t == nil || t.channel == nil || t.decoder == nil || p.Intent.Action != "migrate" {
		return errBinding
	}
	if _, err := unlock.CheckRegistration(ctx, cfg); err != nil {
		return errBinding
	}
	dest := unlock.MountPoint + "/files"
	if !trustedDir(dest) || !unused(dest+"/import") {
		return errCollision
	}
	f, err := os.OpenFile(dest, unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_RDONLY, 0)
	if err != nil {
		return errBinding
	}
	defer f.Close()
	var st unix.Statfs_t
	if unix.Fstatfs(int(f.Fd()), &st) != nil || st.Type != unix.BTRFS_SUPER_MAGIC || st.Bavail*uint64(st.Bsize) < t.manifest.Bytes+(64<<20) {
		return errors.New("space")
	}
	if err := beforeWrite(ctx, "copy", 0, 91); err != nil {
		return err
	}
	if unix.Sendmsg(int(t.channel.Fd()), []byte{1}, unix.UnixRights(int(f.Fd())), nil, 0) != nil {
		return errVolume
	}
	var reply volumeReply
	if t.decoder.Decode(&reply) != nil || reply.Write {
		return errVolume
	}
	if reply.Problem != "" {
		return errors.New(reply.Problem)
	}
	if reply.Manifest != t.manifest {
		return errVerify
	}
	if err := checkpoint(ctx, "verifying", "copy", 0, 95); err != nil {
		return err
	}
	if _, err := unlock.CheckRegistration(ctx, cfg); err != nil {
		return errBinding
	}
	// Publish only after the source verified, unmounted and passed its final
	// identity check. Do not expose a partial copy as a complete import.
	if err := beforeWrite(ctx, "publish", 0, 96); err != nil {
		return err
	}
	if unix.Renameat2(int(f.Fd()), ".incoming-"+p.ID, int(f.Fd()), "import", unix.RENAME_NOREPLACE) != nil || f.Sync() != nil {
		return errJournal
	}
	return nil
}

func migrationAttributes(root *os.Root, name string) (string, error) {
	// Both trees are inaccessible to writers during comparison. Use l* to
	// include attributes of symlinks themselves without touching their targets.
	dir, err := root.Open(".")
	if err != nil {
		return "", errVolume
	}
	defer dir.Close()
	path := fmt.Sprintf("/proc/self/fd/%d/%s", dir.Fd(), name)
	size, err := unix.Llistxattr(path, nil)
	if err != nil || size > 65536 {
		return "", errAccess
	}
	if size == 0 {
		return "", nil
	}
	data := make([]byte, size)
	n, err := unix.Llistxattr(path, data)
	if err != nil || n != size {
		return "", errAccess
	}
	keys := strings.Split(strings.TrimSuffix(string(data), "\x00"), "\x00")
	slices.Sort(keys)
	digest := ""
	for _, key := range keys {
		size, err := unix.Lgetxattr(path, key, nil)
		if err != nil || size > 65536 {
			return "", errAccess
		}
		value := make([]byte, size)
		if n, err := unix.Lgetxattr(path, key, value); err != nil || n != size {
			return "", errAccess
		}
		digest = identity(digest, []byte(key), value)
	}
	return digest, nil
}

func migrateVolume(ctx context.Context, p Plan, pipe *os.File) (migrationManifest, error) {
	var manifest migrationManifest
	inv, err := Scan(ctx, "/")
	if err != nil || inv.Revision != p.Intent.Revision {
		return manifest, errBinding
	}
	selected, err := Prepare(inv, p.Intent)
	if err != nil {
		return manifest, err
	}
	src, err := migrationSource(inv, selected)
	if err != nil {
		return manifest, err
	}
	f, err := Pin(src)
	if err != nil {
		return manifest, err
	}
	defer f.Close()
	plan := Plan{Disks: []Disk{src}, Intent: Intent{Action: "preview"}}
	err = mountLayer(ctx, plan, []*os.File{f}, nil, false, func(root *os.Root, sig signature) error {
		if root == nil || sig.uuid != src.UUID {
			return errBinding
		}
		if sig.kind == "btrfs" {
			source, e := root.Open(".")
			if e != nil {
				return errVolume
			}
			defer source.Close()
			id, e := volumeTool(ctx, []*os.File{source}, nil, btrfs, "inspect-internal", "rootid", volumeFD)
			if e != nil {
				return errUnsupported
			}
			subs, e := volumeTool(ctx, []*os.File{source}, nil, btrfs, "subvolume", "list", volumeFD)
			if e != nil || !wholeTree(id, subs) {
				return errUnsupported
			}
		}
		manifest, err = migrationDigest(ctx, root)
		if err != nil {
			return err
		}
		if !migrationMounted(ctx, src, f) || json.NewEncoder(pipe).Encode(volumeReply{Write: true, Manifest: manifest}) != nil {
			return errBinding
		}
		buf := make([]byte, 1)
		control := make([]byte, unix.CmsgSpace(4))
		n, oob, flags, _, err := unix.Recvmsg(int(pipe.Fd()), buf, control, unix.MSG_CMSG_CLOEXEC)
		if err != nil || n != 1 || buf[0] != 1 || flags&unix.MSG_CTRUNC != 0 {
			return errVolume
		}
		messages, err := unix.ParseSocketControlMessage(control[:oob])
		if err != nil || len(messages) != 1 {
			return errVolume
		}
		fds, err := unix.ParseUnixRights(&messages[0])
		if err != nil || len(fds) != 1 {
			return errVolume
		}
		dest := os.NewFile(uintptr(fds[0]), "destination")
		defer dest.Close()
		if !migrationMounted(ctx, src, f) {
			return errBinding
		}
		return copyAndCheck(ctx, root, dest, p.ID, manifest)
	})
	if err == nil && !sameBlock(ctx, src, f) {
		err = errBinding
	}
	return manifest, err
}

func copyAndCheck(ctx context.Context, root *os.Root, dest *os.File, id string, want migrationManifest) error {
	src, err := root.Open(".")
	if err != nil {
		return errVolume
	}
	defer src.Close()
	name := ".incoming-" + id
	if unix.Mkdirat(int(dest.Fd()), name, 0700) != nil {
		return errCollision
	}
	cmd := exec.CommandContext(ctx, "/usr/bin/cp", "-a", "--one-file-system", "--", volumeFD+"/.", "/proc/self/fd/4/"+name+"/")
	cmd.Env = []string{"LC_ALL=C", "PATH=/usr/bin:/bin"}
	cmd.ExtraFiles = []*os.File{src, dest}
	cmd.SysProcAttr = &unix.SysProcAttr{Pdeathsig: unix.SIGKILL}
	var stderr boundedText
	cmd.Stderr = &stderr
	if cmd.Run() != nil {
		return copyFailure(stderr.buffer.Bytes())
	}
	if err := unix.Syncfs(int(dest.Fd())); err != nil {
		if err == unix.ENOSPC || err == unix.EDQUOT {
			return errors.New("space")
		}
		return errors.New("copy_failed")
	}

	// A tiny inline file can still fit in Btrfs metadata after ordinary data
	// space is exhausted. Preserve the working space promised at preflight.
	var space unix.Statfs_t
	if unix.Fstatfs(int(dest.Fd()), &space) != nil {
		return errVerify
	}
	if space.Bavail*uint64(space.Bsize) < 64<<20 {
		return errors.New("space")
	}
	staged, err := os.OpenRoot(fmt.Sprintf("/proc/self/fd/%d/%s", dest.Fd(), name))
	if err != nil {
		return errBinding
	}
	defer staged.Close()
	for _, tree := range []*os.Root{root, staged} {
		got, err := migrationDigest(ctx, tree)
		if err != nil || got != want {
			return errVerify
		}
	}
	return nil
}

// A private Btrfs mount still appears in global sysfs. Ignore only our
// verified Btrfs membership while comparing the original source binding.
// A new host mount or holder must still invalidate the transfer.
func migrationMounted(ctx context.Context, src Disk, f *os.File) bool {
	if src.Format != "btrfs" {
		return sameBlock(ctx, src, f)
	}
	if !blockMatches(f, src) {
		return false
	}
	boot, blocks, err := look.Blocks(ctx, "/")
	if err != nil {
		return false
	}
	var parent look.BlockFacts
	for _, b := range blocks {
		if b.Device == src.Parent {
			parent = b
			parent.Writes = 0
		}
		if b.Device != src.Device {
			continue
		}
		if len(b.Mounts) != 1 || b.Mounts[0] != "btrfs:"+src.UUID {
			return false
		}
		b.Mounts = nil
		if src.Parent == "" {
			parent = b
		}
		return src.binding == identity(boot, parent, b)
	}
	return false
}
