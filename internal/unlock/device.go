package unlock

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/tarikbc/KnurlOS/internal/file"
)

// Keep literal input bytes. Nothing from the tool's stderr enters a log.
func pipe(cmd *exec.Cmd, key []byte) ([]byte, error) {
	cmd.Stdin = bytes.NewReader(key)
	cmd.Env = []string{"LC_ALL=C", "PATH=/usr/sbin:/usr/bin:/sbin:/bin"}
	cmd.WaitDelay = time.Second
	return cmd.Output()
}

func fits(data []byte) bool {
	var header struct {
		Keyslots map[string]struct {
			KDF struct {
				Type   string
				Memory int
			}
		}
	}
	if json.Unmarshal(data, &header) != nil || len(header.Keyslots) == 0 {
		return false
	}
	for _, slot := range header.Keyslots {
		switch slot.KDF.Type {
		case "argon2id", "argon2i":
			if slot.KDF.Memory < 1 || slot.KDF.Memory > 512*1024 {
				return false
			}
		case "pbkdf2":
		default:
			return false
		}
	}
	return true
}

func openMember(ctx context.Context, m Member, key []byte, readonly bool) string {
	v := m.Volume
	f, err := os.OpenFile("/dev/"+v.Device, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return "hardware"
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || info.Mode()&(os.ModeDevice|os.ModeCharDevice) != os.ModeDevice {
		return "stale"
	}
	// Linux dev_t. Check the opened device, then use that descriptor for all
	// three cryptsetup calls, even if udev renames the disk.
	r := uint64(info.Sys().(*syscall.Stat_t).Rdev)
	if fmt.Sprintf("%d:%d", r>>8&0xfff|r>>32&0xfffff000, r&0xff|r>>12&0xffffff00) != v.Number {
		return "stale"
	}
	const path = "/proc/self/fd/3"
	run := func(input []byte, args ...string) ([]byte, error) {
		cmd := exec.CommandContext(ctx, "/usr/sbin/cryptsetup", args...)
		cmd.ExtraFiles = []*os.File{f}
		return pipe(cmd, input)
	}
	id, err := run(nil, "luksUUID", path)
	if err != nil || strings.TrimSpace(string(id)) != v.UUID {
		return "stale"
	}
	meta, err := run(nil, "luksDump", "--dump-json-metadata", path)
	if err != nil {
		return "hardware"
	}
	if !fits(meta) {
		return "incompatible"
	}
	args := []string{"open", "--type", "luks2", "--tries", "1", "--key-file=-"}
	if readonly {
		args = append(args, "--readonly")
	}
	_, err = run(key, append(args, path, m.mapper())...)
	if err == nil {
		return ""
	}
	if ctx.Err() != nil {
		return "timeout"
	}
	if exit, ok := errors.AsType[*exec.ExitError](err); ok && exit.ExitCode() == 2 {
		return "wrong_secret"
	}
	return "hardware"
}

func closeMember(m Member) {
	// Never close an existing mapping that someone substituted during a failure.
	path, err := filepath.EvalSymlinks("/dev/mapper/" + m.mapper())
	if err != nil {
		return
	}
	id, err := os.ReadFile("/sys/block/" + filepath.Base(path) + "/dm/uuid")
	if err != nil || strings.TrimSpace(string(id)) != "CRYPT-LUKS2-"+strings.ReplaceAll(m.Volume.UUID, "-", "")+"-"+m.mapper() {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = exec.CommandContext(ctx, "/usr/sbin/cryptsetup", "close", m.mapper()).Run()
}

// Systemd performs the mount in the host namespace. No path comes from HTTP.
func mount(ctx context.Context, p Plan, ro bool) string {
	var first string
	for _, m := range p.Members {
		if m.State != "missing" {
			first = "/dev/mapper/" + m.mapper()
			break
		}
	}
	if first == "" {
		return "missing"
	}
	if err := exec.CommandContext(ctx, "udevadm", "settle", "--timeout=10").Run(); err != nil {
		return "hardware"
	}
	fresh, err := Discover(ctx, "/")
	if err != nil || fresh.proof != p.proof || fresh.Mounted != p.Mounted || fresh.Missing != p.Missing {
		return "stale"
	}
	for i, m := range fresh.Members {
		old := p.Members[i].Volume
		if m.State == "missing" && p.Members[i].State == "missing" {
			continue
		}
		if m.State != "open" || old.Device != m.Volume.Device || old.Number != m.Volume.Number {
			return "stale"
		}
	}
	if fresh.Mounted {
		if ro || fresh.State != "open" || fresh.ReadOnly {
			return "stale"
		}
		return startTarget(ctx, fresh)
	}
	// Do not hide an existing mount or a directory with old files.
	if target, err := filepath.EvalSymlinks("/srv"); err != nil || target != "/srv" {
		return "mount_failed"
	}
	if st, err := os.Lstat(MountPoint); err == nil {
		if !st.IsDir() || !protected(st, "/") {
			return "mount_failed"
		}
		files, err := os.ReadDir(MountPoint)
		if err != nil || len(files) > 0 {
			return "mount_failed"
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return "mount_failed"
	}
	opts := MountOptions(p.Config, ro)
	command := exec.CommandContext(ctx, "systemd-mount", "--no-ask-password", "--collect", "--type=btrfs", "--options="+opts, first, MountPoint)
	if ro {
		// A Btrfs device with a missing peer never satisfies the normal
		// systemd .device prerequisite. Only the explicit recovery action can
		// ask a transient system service for a read-only mount instead.
		command = exec.CommandContext(ctx, "systemd-run", "--quiet", "--collect", "--wait", "--unit=knurlos-recovery", "--property=RuntimeMaxSec=45s", "/usr/bin/mount", "-t", "btrfs", "-o", opts, first, MountPoint)
	}
	if err := command.Run(); err != nil {
		return "mount_failed"
	}
	current, err := Discover(ctx, "/")
	if err != nil || !current.Mounted || current.ReadOnly != ro || current.proof != p.proof || current.Missing != p.Missing {
		_ = exec.CommandContext(ctx, "systemctl", "stop", "srv-knurl.mount").Run()
		return "mount_failed"
	}
	if ro {
		return ""
	}
	if current.State != "open" {
		return "mount_failed"
	}
	return startTarget(ctx, current)
}

func startTarget(ctx context.Context, current Plan) string {
	proof := ""
	if current.mirror {
		proof = current.proof
		if current.triple {
			proof += ":2"
		}
	}
	if file.Save(proofPath, []byte(proof)) != nil {
		return "hardware"
	}
	if err := exec.CommandContext(ctx, "systemctl", "start", Target).Run(); err != nil {
		return "service_failed"
	}
	for _, unit := range current.Units {
		if err := exec.CommandContext(ctx, "systemctl", "is-active", "--quiet", unit).Run(); err != nil {
			return "service_failed"
		}
	}
	return ""
}

// MountOptions keeps the read-only recovery contract after an abrupt stop.
// A new managed set uses full transactions for fsync so the most recent
// durable files are visible without modifying the survivor during replay.
// Leave the write policy of existing registrations unchanged.
func MountOptions(cfg Config, ro bool) string {
	const base = "noatime,nodev,nosuid"
	if ro {
		return base + ",ro,degraded,nologreplay"
	}
	if cfg.SyncWrites {
		return base + ",notreelog"
	}
	return base
}
