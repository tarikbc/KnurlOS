package storage

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

const volumeFD = "/proc/self/fd/3"

type boundedText struct{ buffer bytes.Buffer }

func (b *boundedText) Write(p []byte) (int, error) {
	if len(p) > 1<<20-b.buffer.Len() {
		return 0, errVolume
	}
	return b.buffer.Write(p)
}

func volumeTool(ctx context.Context, devices []*os.File, secret []byte, tool string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, tool, args...)
	cmd.ExtraFiles = devices
	cmd.Env = []string{"LC_ALL=C", "PATH=/usr/sbin:/usr/bin:/sbin:/bin"}
	cmd.Stdin = bytes.NewReader(secret)
	cmd.WaitDelay = time.Second
	cmd.SysProcAttr = &unix.SysProcAttr{Pdeathsig: unix.SIGKILL}
	var out boundedText
	cmd.Stdout = &out
	if err := cmd.Run(); err != nil {
		return nil, err
	}
	return out.buffer.Bytes(), nil
}

func exitCode(err error, code int) bool {
	var result *exec.ExitError
	return errors.As(err, &result) && result.ExitCode() == code
}

type signature struct{ kind, uuid string }

// Low-level blkid refuses ambiguous probes. Also enumerate old signatures
// hidden by higher-priority filesystem, RAID or partition-table metadata.
func probeVolume(ctx context.Context, f *os.File, d Disk) (signature, error) {
	var sig signature
	files := []*os.File{f}
	old, err := volumeTool(ctx, files, nil, "/usr/sbin/wipefs", "--no-act", "--noheadings", "--output", "TYPE", volumeFD)
	if err != nil {
		return sig, errProbe
	}
	data, err := volumeTool(ctx, files, nil, "/usr/sbin/blkid", "--probe", "--output", "export", volumeFD)
	if err != nil && !((d.Reason == "inspect" || d.State == "blank") && exitCode(err, 2)) {
		return sig, errProbe
	}
	for line := range strings.Lines(string(data)) {
		k, v, _ := strings.Cut(strings.TrimSpace(line), "=")
		switch k {
		case "TYPE":
			sig.kind = v
		case "UUID":
			sig.uuid = v
		case "PTTYPE":
			return sig, errProbe
		case "PART_ENTRY_UUID":
			if d.PartUUID != v {
				return sig, errBinding
			}
		}
	}
	kinds := strings.Fields(string(old))
	if len(kinds) == 0 && sig.kind != "" {
		return sig, errProbe
	}
	for _, k := range kinds {
		if k != sig.kind {
			return sig, errProbe
		}
	}
	if d.ID != "" && (d.Format != sig.kind || d.UUID != sig.uuid) {
		return sig, errors.New("stale_signature")
	}
	if sig.kind == "" {
		if d.Reason != "inspect" && d.State != "blank" || !zeroSamples(f, d.Size) {
			return sig, errProbe
		}
		return signature{kind: "blank"}, nil
	}
	if !diskUUID.MatchString(sig.uuid) {
		return sig, errProbe
	}
	return sig, nil
}

func checkClean(ctx context.Context, sig signature, f *os.File, expected int) error {
	switch sig.kind {
	case "ext4":
		if !ext4Clean(f) {
			return errReplay
		}
	case "btrfs":
		var super [4096]byte
		if _, err := f.ReadAt(super[:], 64<<10); err != nil {
			return errProbe
		}
		le := binary.LittleEndian
		if string(super[64:72]) != "_BHRfS_M" || le.Uint64(super[136:]) != uint64(expected) {
			return errUnsupported
		}
		if le.Uint64(super[96:]) != 0 || le.Uint64(super[56:])&4 != 0 {
			return errReplay
		}
	case "xfs":
		if _, err := os.Stat("/usr/sbin/xfs_repair"); err != nil {
			return errUnsupported
		}
		if _, err := volumeTool(ctx, []*os.File{f}, nil, "/usr/sbin/xfs_repair", "-n", "-m", "128", volumeFD); err != nil {
			return errReplay
		}
	default:
		return errUnsupported
	}
	return nil
}

type volumeLayer struct {
	members []*os.File
	file    *os.File
	signature
	release func() error
}

func openLayer(ctx context.Context, p Plan, files []*os.File, secret []byte, write bool) (volumeLayer, error) {
	var layer volumeLayer
	for i, f := range files {
		sig, err := probeVolume(ctx, f, p.Disks[i])
		if err != nil {
			return layer, err
		}
		layer.signature = sig
	}
	layer.file = files[0]
	layer.release = func() error { return nil }
	var err error
	switch layer.kind {
	case "blank":
		return layer, nil
	case "crypto_LUKS":
		if len(files) > 1 {
			if write {
				return layer, errUnsupported
			}
			return openEncryptedSet(ctx, p.Disks, files, secret)
		}
		layer.file, layer.release, err = openLUKS(ctx, p.Disks[0], files[0], secret, write)
	case memberFormat:
		layer.file, layer.release, err = openMirror(ctx, p.Disks, files, write)
	default:
		if len(secret) > 0 {
			return layer, errBad
		}
	}
	if err != nil {
		return layer, err
	}
	if layer.file != files[0] {
		layer.signature, err = probeVolume(ctx, layer.file, Disk{})
	}
	if err == nil {
		err = checkClean(ctx, layer.signature, layer.file, 1)
	}
	if err != nil {
		if layer.release() != nil {
			return layer, errAttention
		}
		return layer, err
	}
	return layer, nil
}

func volumeFact(name, path string) string {
	b, _ := os.ReadFile(filepath.Join("/sys/block", name, path))
	return strings.TrimSpace(string(b))
}

// Inspect the exact kernel device, its parent set and its read-only bit.
func ownedLayer(path string, disks []Disk, write bool, owns func(string) bool, release func(context.Context) error) (*os.File, func() error, error) {
	name := filepath.Base(path)
	valid := func() bool {
		if !owns(name) {
			return false
		}
		entries, err := os.ReadDir("/sys/block/" + name + "/slaves")
		if err != nil || len(entries) != len(disks) {
			return false
		}
		for _, s := range entries {
			if !slices.ContainsFunc(disks, func(d Disk) bool {
				return d.Device == s.Name() && d.MajorMinor == volumeFact(name, "slaves/"+s.Name()+"/dev")
			}) {
				return false
			}
		}
		return true
	}
	f, err := os.OpenFile(path, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	closeLayer := func() error {
		if f != nil {
			f.Close()
		}
		if !valid() {
			return errAttention
		}
		ctx, cancel := context.WithTimeout(context.Background(), 7*time.Second)
		defer cancel()
		if release(ctx) != nil {
			return errAttention
		}
		return nil
	}
	if err != nil || !valid() || volumeFact(name, "ro") != map[bool]string{true: "0", false: "1"}[write] {
		if closeLayer() != nil {
			return nil, nil, errAttention
		}
		return nil, nil, errBinding
	}
	var st unix.Stat_t
	if unix.Fstat(int(f.Fd()), &st) != nil || st.Mode&unix.S_IFMT != unix.S_IFBLK || volumeFact(name, "dev") != fmt.Sprintf("%d:%d", unix.Major(st.Rdev), unix.Minor(st.Rdev)) {
		if closeLayer() != nil {
			return nil, nil, errAttention
		}
		return nil, nil, errBinding
	}
	return f, closeLayer, nil
}

func openLUKS(ctx context.Context, d Disk, f *os.File, secret []byte, write bool) (*os.File, func() error, error) {
	const crypt = "/usr/sbin/cryptsetup"
	if len(secret) == 0 {
		return nil, nil, errors.New("wrong_secret")
	}
	files := []*os.File{f}
	meta, err := volumeTool(ctx, files, nil, crypt, "luksDump", "--dump-json-metadata", volumeFD)
	if err != nil || !boundedLUKS(meta) {
		return nil, nil, errUnsupported
	}
	name := "knurlos-" + strings.ToLower(rand.Text())
	args := []string{"open", "--type", "luks2", "--tries", "1", "--key-file=-"}
	if !write {
		args = append(args, "--readonly")
	}
	if _, err := volumeTool(ctx, files, secret, crypt, append(args, volumeFD, name)...); err != nil {
		if exitCode(err, 2) {
			return nil, nil, errors.New("wrong_secret")
		}
		return nil, nil, errVolume
	}
	owns := func(kernel string) bool {
		return volumeFact(kernel, "dm/name") == name && volumeFact(kernel, "dm/uuid") == "CRYPT-LUKS2-"+strings.ReplaceAll(d.UUID, "-", "")+"-"+name
	}
	closeLayer := func(ctx context.Context) error { _, err := volumeTool(ctx, nil, nil, crypt, "close", name); return err }
	paths, _ := filepath.Glob("/sys/block/dm-*")
	for _, path := range paths {
		kernel := filepath.Base(path)
		if owns(kernel) {
			return ownedLayer("/dev/"+kernel, []Disk{d}, write, owns, closeLayer)
		}
	}
	return nil, nil, errAttention
}

// Match the opener's per-slot memory ceiling. Never start conversion,
// detached headers, integrity or reencryption during disk discovery.
func boundedLUKS(meta []byte) bool {
	var header struct {
		Keyslots map[string]struct {
			Type string
			KDF  struct {
				Type   string
				Memory int
			}
		}
		Segments map[string]struct {
			Type      string
			Integrity any
		}
	}
	if json.Unmarshal(meta, &header) != nil || len(header.Keyslots) == 0 || len(header.Segments) != 1 {
		return false
	}
	for _, seg := range header.Segments {
		if seg.Type != "crypt" || seg.Integrity != nil {
			return false
		}
	}
	for _, slot := range header.Keyslots {
		if slot.Type != "luks2" {
			return false
		}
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

// Only a complete, clean RAID1 can be assembled. A matching UUID alone
// cannot prove a complete set, or that both copies are current.
func mirrorEvidence(data []byte, uuid string, count int) (int, string, error) {
	fields := map[string]string{}
	for line := range strings.Lines(string(data)) {
		k, v, ok := strings.Cut(line, " : ")
		if ok {
			fields[strings.TrimSpace(k)] = strings.TrimSpace(v)
		}
	}
	role, err := strconv.Atoi(strings.TrimPrefix(fields["Device Role"], "Active device "))
	state, _, _ := strings.Cut(fields["Array State"], " ")
	id := strings.ReplaceAll(fields["Array UUID"], ":", "")
	if err != nil || role < 0 || role >= count || fields["Raid Level"] != "raid1" || fields["State"] != "clean" || fields["Raid Devices"] != strconv.Itoa(count) || fields["Events"] == "" || state != strings.Repeat("A", count) || id != strings.ReplaceAll(uuid, "-", "") {
		return 0, "", errProbe
	}
	return role, fields["Events"], nil
}

func openMirror(ctx context.Context, disks []Disk, files []*os.File, write bool) (*os.File, func() error, error) {
	const md = "/usr/sbin/mdadm"
	uuid := disks[0].UUID
	used := map[int]bool{}
	var events string
	path := "/dev/md/kn" + strings.ToLower(rand.Text()[:16])
	args := []string{"--assemble", "--config=none", "--readonly", path}
	for i, f := range files {
		data, err := volumeTool(ctx, []*os.File{f}, nil, md, "--examine", volumeFD)
		if err != nil {
			return nil, nil, errors.New("array_examine")
		}
		role, n, err := mirrorEvidence(data, uuid, len(files))
		if err != nil || used[role] || events != "" && events != n {
			return nil, nil, errProbe
		}
		used[role], events = true, n
		args = append(args, fmt.Sprintf("/proc/self/fd/%d", 3+i))
	}
	if _, err := volumeTool(ctx, files, nil, md, args...); err != nil {
		return nil, nil, errors.New("array_assembly")
	}
	real, err := filepath.EvalSymlinks(path)
	if err != nil || !strings.HasPrefix(real, "/dev/md") {
		return nil, nil, errAttention
	}
	owns := func(name string) bool {
		return strings.NewReplacer(":", "", "-", "").Replace(volumeFact(name, "md/uuid")) == strings.ReplaceAll(uuid, "-", "") && volumeFact(name, "md/level") == "raid1"
	}
	stop := func(ctx context.Context) error { _, err := volumeTool(ctx, nil, nil, md, "--stop", real); return err }
	f, release, err := ownedLayer(real, disks, false, owns, stop)
	if err != nil {
		return nil, nil, err
	}
	name := filepath.Base(real)
	if volumeFact(name, "md/degraded") != "0" || volumeFact(name, "md/array_state") != "readonly" {
		if release() != nil {
			return nil, nil, errAttention
		}
		return nil, nil, errProbe
	}
	if write {
		if _, err := volumeTool(ctx, nil, nil, md, "--readwrite", real); err != nil || volumeFact(name, "ro") != "0" {
			if release() != nil {
				return nil, nil, errAttention
			}
			return nil, nil, errors.New("array_writable")
		}
	}
	return f, release, nil
}

// Check every unlocked member before one read-only Btrfs mount. Register
// only the transient device mappings created here. Never scan other disks.
func openEncryptedSet(ctx context.Context, disks []Disk, files []*os.File, secret []byte) (layer volumeLayer, result error) {
	var release []func() error
	layer.release = func() error {
		var problem error
		for _, closeMember := range slices.Backward(release) {
			if closeMember() != nil {
				problem = errAttention
			}
		}
		return problem
	}
	defer func() {
		if result != nil && layer.release() != nil {
			result = errAttention
		}
	}()
	var paths []string
	for i, f := range files {
		if disks[i].Format != "crypto_LUKS" {
			return layer, errUnsupported
		}
		mapped, closeMember, err := openLUKS(ctx, disks[i], f, secret, false)
		if err != nil {
			return layer, err
		}
		release = append(release, closeMember)
		sig, err := probeVolume(ctx, mapped, Disk{})
		if err != nil || sig.kind != "btrfs" || i > 0 && layer.signature != sig {
			return layer, errBinding
		}
		if err := checkClean(ctx, sig, mapped, len(files)); err != nil {
			return layer, err
		}
		layer.signature = sig
		layer.members = append(layer.members, mapped)
		paths = append(paths, mapped.Name())
	}
	layer.file = layer.members[0]
	if _, err := volumeTool(ctx, nil, nil, btrfs, append([]string{"device", "scan"}, paths...)...); err != nil {
		return layer, errVolume
	}
	return layer, nil
}
