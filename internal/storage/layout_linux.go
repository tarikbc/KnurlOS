package storage

import (
	"bytes"
	"context"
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

	"github.com/tarikbc/KnurlOS/internal/file"
	"github.com/tarikbc/KnurlOS/internal/look"
	"github.com/tarikbc/KnurlOS/internal/unlock"
)

const configPath = "/etc/knurlos/disks.json"
const btrfs = "/usr/bin/btrfs"

var migrateData func(context.Context, Plan, unlock.Config) error
var snapshot func(context.Context, Plan) error

func init() {
	workers["create"] = func(ctx context.Context, p Plan, r Request) error {
		_, e := Create(ctx, p, r.Secret, r.Paper)
		return e
	}
	observations = append(observations, observeManaged)
}
func observeManaged(ctx context.Context, inv Inventory, s *Summary) {
	if !s.Managed {
		if _, err := os.Lstat(configPath); errors.Is(err, os.ErrNotExist) {
			s.Actions = append(s.Actions, "create")
		}
		return
	}
	p, err := unlock.Discover(ctx, "/")
	if err != nil {
		return
	}
	for _, m := range p.Members {
		if m.State == "missing" {
			s.Members = append(s.Members, Member{"missing-" + strconv.Itoa(m.Number), m.Number, m.Label, true})
		}
	}
	if p.Missing == 1 && p.Degraded && !p.Mounted {
		if last, err := knownLayout(p.Config); err == nil && last.Copies >= 2 {
			s.Copies = last.Copies
			s.Actions = append(s.Actions, "replace")
			if len(p.Members) > last.Copies {
				s.Actions = append(s.Actions, "rebuild")
			}
		}
	}
	if p.State != "open" || p.ReadOnly {
		return
	}
	spaceKnown := false
	for _, st := range mustStores(ctx) {
		if st.Path == unlock.MountPoint && st.ID == p.Config.Filesystem {
			s.Used, s.Free = st.Used, st.Free
			spaceKnown = st.Problem == "" && (st.Used > 0 || st.Free > 0)
			if st.Work != "" || st.Lost || st.Have != st.Want || !st.Counted {
				return
			}
		}
	}
	if !spaceKnown {
		return
	}
	var managed []Disk
	for _, d := range inv.Disks {
		if d.State == "managed" {
			managed = append(managed, d)
		}
	}
	if !matchesManaged(Plan{Disks: managed}, p) {
		return
	}
	for k := 1; k <= 3; k++ {
		layout, e := LayoutFor(managed, k)
		if e == nil && profiles(p.Config.Filesystem, layout) {
			s.Verified = true
			s.Copies = k
			break
		}
	}
	s.Paper = p.Config.Recovery == "groups"
	for _, action := range []string{"check", "convert", "add", "replace", "passphrase", "recovery"} {
		if workers[action] != nil && (s.Paper || action == "check" || action == "convert") {
			s.Actions = append(s.Actions, action)
		}
	}
	if b, e := os.ReadFile(stateDir + "/manual-check"); e == nil {
		s.LastManualCheck, _ = time.Parse(time.RFC3339, string(b))
	}
}
func mustStores(ctx context.Context) []look.Storage {
	_, s, e := look.Volumes(ctx, "/")
	if e != nil {
		return nil
	}
	return s
}
func newIdentity(d Disk, id string) unlock.Identity {
	m := unlock.Identity{UUID: id, Number: d.Number, Serial: d.Serial}
	if d.Partition > 0 {
		m.PartUUID = d.PartUUID
		m.Start = d.Start
		m.Sectors = d.Size / 512
	}
	return m
}
func unused(path string) bool { _, err := os.Lstat(path); return errors.Is(err, os.ErrNotExist) }
func openNew(ctx context.Context, d Disk, f *os.File, key, paper []byte, progress int) (unlock.Identity, error) {
	var m unlock.Identity
	if !blockMatches(f, d) || !sameBlock(ctx, d, f) || d.Number < 1 || !unused(mapped(d.Number)) {
		return m, errBinding
	}
	if err := beforeWrite(ctx, "format", d.Number, progress); err != nil {
		return m, err
	}
	args := append([]string{"luksFormat", "--type=luks2", "--sector-size=4096", "--key-file=-", "--batch-mode"}, derivation...)
	if _, err := volumeTool(ctx, []*os.File{f}, key, crypt, append(args, volumeFD)...); err != nil {
		return m, errors.New("format_failed")
	}
	id, err := uuidOf(ctx, f)
	if err != nil {
		return m, err
	}
	m = newIdentity(d, id)
	if err = saveHeader(ctx, f, id); err != nil {
		return m, err
	}
	if err = checkpoint(ctx, "running", "recovery_slot", d.Number, progress); err != nil {
		return m, err
	}
	if err = installSlot(ctx, f, key, paper, 1); err != nil {
		return m, err
	}
	if err = saveHeader(ctx, f, id); err != nil {
		return m, err
	}
	if err = checkpoint(ctx, "verifying", "verify_keys", d.Number, progress); err != nil {
		return m, err
	}
	if err = verifyKey(ctx, f, paper, 1); err != nil {
		return m, err
	}
	if !blockMatches(f, d) {
		return m, errBinding
	}
	if _, err = volumeTool(ctx, []*os.File{f}, key, crypt, "open", "--key-slot=0", "--type=luks2", "--tries=1", "--key-file=-", volumeFD, mapper(d.Number)); err != nil {
		return m, errCrypt
	}
	if waitUdev(ctx) != nil || !mappingMatches(m) {
		return m, errBinding
	}
	return m, nil
}
func mappingMatches(m unlock.Identity) bool {
	dst, err := filepath.EvalSymlinks(mapped(m.Number))
	if err != nil {
		return false
	}
	id, err := os.ReadFile("/sys/block/" + filepath.Base(dst) + "/dm/uuid")
	return err == nil && strings.TrimSpace(string(id)) == "CRYPT-LUKS2-"+strings.ReplaceAll(m.UUID, "-", "")+"-"+mapper(m.Number)
}
func closeMappings(members []unlock.Identity) {
	for _, m := range slices.Backward(members) {
		if mappingMatches(m) {
			_ = tool(context.Background(), crypt, "close", mapper(m.Number))
		}
	}
}
func rootDirs() error {
	for _, p := range []string{"/etc/knurlos", "/srv"} {
		if !trustedDir(p) {
			return errAttention
		}
	}
	if err := os.MkdirAll("/var/lib/knurlos-open", 0700); err != nil {
		return errJournal
	}
	if !trustedDir("/var/lib/knurlos-open") {
		return errJournal
	}
	return nil
}
func emptyTarget() error {
	if unused(unlock.MountPoint) {
		return nil
	}
	if !trustedDir(unlock.MountPoint) {
		return errAttention
	}
	entries, err := os.ReadDir(unlock.MountPoint)
	if err != nil || len(entries) != 0 {
		return errAttention
	}
	data, err := os.ReadFile("/proc/self/mountinfo")
	if err != nil {
		return errAttention
	}
	for line := range strings.Lines(string(data)) {
		f := strings.Fields(line)
		if len(f) >= 5 && f[4] == unlock.MountPoint {
			return errAttention
		}
	}
	return nil
}
func register(ctx context.Context, cfg unlock.Config, expected []byte, p Plan, layout Layout) error {
	if _, err := unlock.CheckRegistration(ctx, cfg); err != nil {
		return errVerify
	}
	data, err := json.Marshal(cfg)
	if err != nil {
		return errJournal
	}
	old, err := os.ReadFile(configPath)
	if expected == nil && !errors.Is(err, os.ErrNotExist) || expected != nil && (err != nil || !bytes.Equal(old, expected)) {
		return errChanged
	}
	if err := beforeWrite(ctx, "register", 0, 97); err != nil {
		return err
	}
	if err = file.Save(configPath, data); err != nil {
		return errJournal
	}
	if err = recordLayout(ctx, cfg, layout); err != nil {
		return err
	}
	if shouldSaveSettings(cfg.Recovery) {
		if snapshot == nil {
			return errSettings
		}
		if err = snapshot(ctx, p); err != nil {
			return err
		}
		if tool(ctx, btrfs, "filesystem", "sync", unlock.MountPoint) != nil {
			return errVerify
		}
	}
	if err = checkpoint(ctx, "verifying", "services", 0, 99); err != nil {
		return err
	}
	if err = unlock.Activate(ctx, cfg); err != nil {
		return errors.New("service_failed")
	}
	return nil
}

func createPlatform(ctx context.Context, p Plan, pass, paper []byte, layout Layout) error {
	if !unused(configPath) {
		return errors.New("already_registered")
	}
	if len(pass) < 12 {
		return errors.New("short_passphrase")
	}
	if err := rootDirs(); err != nil {
		return err
	}
	if err := emptyTarget(); err != nil {
		return errors.New("target_in_use")
	}
	if err := toolsReady(ctx, layout); err != nil {
		return err
	}
	var files []*os.File
	defer func() { closeAll(files) }()
	for _, d := range p.Disks {
		if d.Number < 1 || d.Number > 999 || !unused(mapped(d.Number)) {
			return errBinding
		}
		f, err := Pin(d)
		if err != nil {
			return err
		}
		files = append(files, f)
	}
	var cfg unlock.Config
	cfg.Recovery = "groups"
	cfg.SyncWrites = true
	mounted := false
	defer func() {
		if !mounted {
			closeMappings(cfg.Members)
		}
	}()
	targets := []string{"-q", "-d", layout.Data, "-m", layout.Metadata, "-O", "block-group-tree", "--csum", "crc32c"}
	for i, d := range p.Disks {
		member, err := openNew(ctx, d, files[i], pass, paper, 5+i*66/len(files))
		if err != nil {
			return err
		}
		cfg.Members = append(cfg.Members, member)
		targets = append(targets, mapped(member.Number))
	}
	clear(pass)
	slices.SortFunc(cfg.Members, func(a, b unlock.Identity) int { return a.Number - b.Number })
	for _, m := range cfg.Members {
		if !mappingMatches(m) {
			return errBinding
		}
	}
	if err := beforeWrite(ctx, "filesystem", 0, 75); err != nil {
		return err
	}
	if err := tool(ctx, "/usr/sbin/mkfs.btrfs", targets...); err != nil {
		return errors.New("filesystem_failed")
	}
	if err := waitUdev(ctx); err != nil {
		return err
	}
	for _, m := range cfg.Members {
		if !mappingMatches(m) {
			return errBinding
		}
		b, err := volumeTool(ctx, nil, nil, "/usr/sbin/blkid", "-p", "-s", "UUID", "-o", "value", mapped(m.Number))
		id := strings.TrimSpace(string(b))
		if err != nil || !diskUUID.MatchString(id) || cfg.Filesystem != "" && id != cfg.Filesystem {
			return errVerify
		}
		cfg.Filesystem = id
	}
	if err := checkpoint(ctx, "verifying", "mount", 0, 81); err != nil {
		return err
	}
	if err := emptyTarget(); err != nil {
		return err
	}
	candidate, e := mountCandidate(ctx, cfg)
	if e != nil {
		return e
	}
	if err := tool(ctx, "/usr/bin/systemd-mount", "--no-ask-password", "--collect", "--type=btrfs", "--options="+unlock.MountOptions(cfg, false), candidate, unlock.MountPoint); err != nil {
		return errors.New("mount_failed")
	}
	mounted = true
	if _, err := unlock.CheckRegistration(ctx, cfg); err != nil {
		return errVerify
	}
	if !profiles(cfg.Filesystem, layout) {
		return errors.New("profiles")
	}
	if err := beforeWrite(ctx, "subvolumes", 0, 89); err != nil {
		return err
	}
	for _, path := range []string{"/apps", "/files", "/system", "/system/private"} {
		if tool(ctx, btrfs, "subvolume", "create", unlock.MountPoint+path) != nil {
			return errors.New("subvolume_failed")
		}
	}
	if err := os.Chmod(privateFolder, 0700); err != nil {
		return errHeader
	}
	if err := file.Save(recoveryFile, paper); err != nil {
		return errHeader
	}
	if err := tool(ctx, btrfs, "property", "set", unlock.MountPoint+"/apps", "compression", "zstd"); err != nil {
		return errors.New("compression_failed")
	}
	if err := os.Mkdir(unlock.MountPoint+"/files/Documents", 0750); err != nil {
		return errVerify
	}
	if err := tool(ctx, btrfs, "property", "set", unlock.MountPoint+"/files/Documents", "compression", "zstd"); err != nil {
		return errors.New("compression_failed")
	}
	if err := tool(ctx, btrfs, "filesystem", "sync", unlock.MountPoint); err != nil {
		return errVerify
	}
	if p.Intent.Action == "migrate" {
		if migrateData == nil {
			return errUnsupported
		}
		if err := migrateData(ctx, p, cfg); err != nil {
			return err
		}
	}
	if err := storeEvidence(ctx, cfg, layout); err != nil {
		return err
	}
	return register(ctx, cfg, nil, p, layout)
}
func toolsReady(ctx context.Context, l Layout) error {
	for _, path := range []string{crypt, "/usr/sbin/mkfs.btrfs", btrfs, "/usr/sbin/blkid", "/usr/bin/systemd-mount", "/usr/bin/udevadm"} {
		st, e := os.Stat(path)
		if e != nil || !st.Mode().IsRegular() || st.Mode().Perm()&0111 == 0 {
			return fmt.Errorf("missing_tool")
		}
	}
	var features boundedText
	cmd := exec.CommandContext(ctx, "/usr/sbin/mkfs.btrfs", "-O", "list-all")
	cmd.Env = []string{"LC_ALL=C", "PATH=/usr/sbin:/usr/bin:/sbin:/bin"}
	cmd.Stderr = &features
	cmd.Stdout = &features
	if cmd.Run() != nil || !supportsLayout(strings.Fields(features.buffer.String())) {
		return errUnsupported
	}
	const base = "/sys/fs/btrfs/features/"
	if _, err := os.Stat(base); errors.Is(err, os.ErrNotExist) {
		// Opening the control node loads the installed kernel module on demand.
		if f, e := os.Open("/dev/btrfs-control"); e == nil {
			f.Close()
		}
	}
	for _, feature := range []string{"block_group_tree", "free_space_tree", "compress_zstd", "raid1c34"} {
		if feature == "raid1c34" && l.Copies != 3 {
			continue
		}
		if _, e := os.Stat(base + feature); e != nil {
			return errUnsupported
		}
	}
	return nil
}

// Debian can withhold readiness from the member it saw before its peers.
// Check only this set. An absent or incomplete result is never permission
// to mount a degraded volume.
func mountCandidate(ctx context.Context, cfg unlock.Config) (string, error) {

	var numbers []int
	for _, m := range cfg.Members {
		if !mappingMatches(m) {
			return "", errBinding
		}
		numbers = append(numbers, m.Number)

	}

	if err := waitUdev(ctx); err != nil {
		return "", err
	}
	check := func(n int) bool {
		b, e := volumeTool(ctx, nil, nil, "/usr/bin/udevadm", "info", "--query=property", "--name", mapped(n))
		data := "\n" + string(b) + "\n"
		return e == nil && strings.Contains(data, "\nID_FS_UUID="+cfg.Filesystem+"\n") && !strings.Contains(data, "\nSYSTEMD_READY=0\n")
	}
	for end := time.Now().Add(4 * time.Second); time.Now().Before(end) && ctx.Err() == nil; {
		if n := readyMember(numbers, check); n != 0 {
			return mapped(n), nil
		}
		time.Sleep(125 * time.Millisecond)
	}
	return "", errors.New("members_not_ready")
}

type lastLayout struct {
	FS      string
	Copies  int
	Members []struct {
		Number int
		UUID   string
		Bytes  uint64
	}
}

const layoutRecord = stateDir + "/layout.json"

func recordLayout(ctx context.Context, cfg unlock.Config, layout Layout) error {
	inv, err := Scan(ctx, "/")
	if err != nil {
		return err
	}
	last := lastLayout{FS: cfg.Filesystem, Copies: layout.Copies}
	for _, m := range cfg.Members {
		at := slices.IndexFunc(inv.Disks, func(d Disk) bool { return d.State == "managed" && d.Serial == m.Serial && d.UUID == m.UUID })
		if at < 0 {
			return errVerify
		}
		last.Members = append(last.Members, struct {
			Number int
			UUID   string
			Bytes  uint64
		}{m.Number, m.UUID, inv.Disks[at].Size})
	}
	raw, err := json.Marshal(last)
	if err != nil || file.Save(layoutRecord, raw) != nil {
		return errJournal
	}
	return nil
}
func knownLayout(cfg unlock.Config) (lastLayout, error) {
	var last lastLayout
	data, err := os.ReadFile(layoutRecord)
	if err != nil || json.Unmarshal(data, &last) != nil || last.FS != cfg.Filesystem || len(last.Members) != len(cfg.Members) || last.Copies < 1 || last.Copies > 3 {
		return last, errAttention
	}
	for i, m := range cfg.Members {
		if last.Members[i].UUID != m.UUID || last.Members[i].Number != m.Number {
			return last, errAttention
		}
	}
	return last, nil
}
