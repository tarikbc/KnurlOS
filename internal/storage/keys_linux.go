package storage

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/tarikbc/KnurlOS/internal/file"
	"github.com/tarikbc/KnurlOS/internal/unlock"
)

const crypt = "/usr/sbin/cryptsetup"
const headerDir = stateDir + "/headers"
const systemFolder = unlock.MountPoint + "/system"
const privateFolder = systemFolder + "/private"
const recoveryFile = privateFolder + "/recovery"

var errKey = errors.New("wrong_secret")
var errHeader = errors.New("header_backup")
var errCrypt = errors.New("key_setup")
var errVerify = errors.New("verification")
var derivation = []string{"--pbkdf=argon2id", "--pbkdf-memory=131072", "--pbkdf-parallel=1", "--iter-time=1200"}

func tool(ctx context.Context, bin string, args ...string) error {
	_, err := volumeTool(ctx, nil, nil, bin, args...)
	return err
}
func waitUdev(ctx context.Context) error {
	if err := tool(ctx, "/usr/bin/udevadm", "settle", "--timeout=10"); err != nil {
		return errBinding
	}
	return nil
}
func uuidOf(ctx context.Context, f *os.File) (string, error) {
	b, err := volumeTool(ctx, []*os.File{f}, nil, crypt, "luksUUID", volumeFD)
	id := strings.TrimSpace(string(b))
	if err != nil || !diskUUID.MatchString(id) {
		return "", errBinding
	}
	return id, nil
}
func verifyKey(ctx context.Context, f *os.File, key []byte, slot int) error {
	args := []string{"open", "--test-passphrase", "--type=luks2", "--tries=1", "--key-file=-"}
	if slot >= 0 {
		args = append(args, "--key-slot="+strconv.Itoa(slot))
	}
	_, err := volumeTool(ctx, []*os.File{f}, key, crypt, append(args, volumeFD)...)
	if err == nil {
		return nil
	}
	if exitCode(err, 2) {
		return errKey
	}
	return errCrypt
}
func installSlot(ctx context.Context, f *os.File, current, next []byte, slot int) error {
	if len(current) < 1 || len(next) < 1 || len(next) > 1024 || bytes.Equal(current, next) {
		return errBad
	}
	read, write, err := os.Pipe()
	if err != nil {
		return errCrypt
	}
	defer read.Close()
	// The input limit fits in the pipe even before the child starts.
	_, err = write.Write(next)
	if errors.Join(err, write.Close()) != nil {
		return errCrypt
	}
	args := append([]string{"luksAddKey", "--batch-mode", "--key-file=-", "--key-slot=" + strconv.Itoa(slot)}, derivation...)
	_, err = volumeTool(ctx, []*os.File{f, read}, current, crypt, append(args, volumeFD, "/proc/self/fd/4")...)
	if err != nil {
		return errCrypt
	}
	return nil
}
func saveHeader(ctx context.Context, f *os.File, uuid string) error {
	if id, e := uuidOf(ctx, f); e != nil || id != uuid {
		return errBinding
	}
	if err := os.MkdirAll(headerDir, 0700); err != nil {
		return errHeader
	}
	temp := filepath.Join(headerDir, ".pending-"+rand.Text())
	defer os.Remove(temp)
	if _, err := volumeTool(ctx, []*os.File{f}, nil, crypt, "luksHeaderBackup", "--header-backup-file", temp, volumeFD); err != nil {
		return errHeader
	}
	backup, err := os.OpenFile(temp, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return errHeader
	}
	defer backup.Close()
	if id, e := uuidOf(ctx, backup); e != nil || id != uuid || backup.Chmod(0600) != nil || backup.Sync() != nil {
		return errHeader
	}
	if os.Rename(temp, filepath.Join(headerDir, uuid+".header")) != nil {
		return errHeader
	}
	dir, err := os.Open(headerDir)
	if err != nil {
		return errHeader
	}
	defer dir.Close()
	if dir.Sync() != nil {
		return errHeader
	}
	return nil
}
func trustedDir(path string) bool {
	st, err := os.Lstat(path)
	return err == nil && st.IsDir() && st.Sys().(*syscall.Stat_t).Uid == 0 && st.Mode().Perm()&0022 == 0
}
func currentKey() ([]byte, error) {
	if !trustedDir(systemFolder) || !trustedDir(privateFolder) {
		return nil, errUnsupported
	}
	f, e := os.OpenFile(recoveryFile, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if e != nil {
		return nil, errUnsupported
	}
	defer f.Close()
	st, e := f.Stat()
	if e != nil || !st.Mode().IsRegular() || st.Mode().Perm() != 0600 || st.Size() != 48 || st.Sys().(*syscall.Stat_t).Uid != 0 || st.Sys().(*syscall.Stat_t).Nlink != 1 {
		return nil, errUnsupported
	}
	b := make([]byte, 48)
	n, e := f.Read(b)
	if n != 48 || e != nil || !validPaper(b) {
		clear(b)
		return nil, errUnsupported
	}
	return b, nil
}
func verifiedOpen(ctx context.Context) (unlock.Plan, error) {
	p, e := unlock.Discover(ctx, "/")
	if e != nil || !p.Mounted || p.ReadOnly || p.Missing > 0 || p.State != "open" {
		return unlock.Plan{}, errAttention
	}
	return p, nil
}
func matchesManaged(p Plan, active unlock.Plan) bool {
	if len(active.Members) == 0 || len(p.Disks) != len(active.Members) {
		return false
	}
	for _, m := range active.Members {
		ok := false
		for _, d := range p.Disks {
			if d.State == "managed" && d.Number == m.Number && d.UUID == m.Volume.UUID && d.Serial == m.Volume.Serial && d.MajorMinor == m.Volume.Number {
				ok = true
				break
			}
		}
		if !ok {
			return false
		}
	}
	return true
}
func verifiedDevices(ctx context.Context, p Plan) ([]*os.File, error) {
	active, e := verifiedOpen(ctx)
	if e != nil || !matchesManaged(p, active) {
		return nil, errBinding
	}
	var devices []*os.File
	for _, d := range p.Disks {
		f, e := PinManaged(ctx, d)
		if e != nil {
			closeAll(devices)
			return nil, e
		}
		devices = append(devices, f)
	}
	return devices, nil
}
func closeAll(files []*os.File) {
	for _, f := range files {
		f.Close()
	}
}

type slots struct{ old, next int }

func chooseSlots(ctx context.Context, f *os.File, old, next []byte) (slots, error) {
	var meta struct{ Keyslots map[string]json.RawMessage }
	b, e := volumeTool(ctx, []*os.File{f}, nil, crypt, "luksDump", "--dump-json-metadata", volumeFD)
	if e != nil || !boundedLUKS(b) || json.Unmarshal(b, &meta) != nil {
		return slots{}, errUnsupported
	}
	if e = verifyKey(ctx, f, next, -1); e == nil {
		return slots{}, errBad
	} else if !errors.Is(e, errKey) {
		return slots{}, e
	}
	s := slots{-1, -1}
	for i := range 32 {
		if _, ok := meta.Keyslots[strconv.Itoa(i)]; !ok {
			if s.next < 0 {
				s.next = i
			}
			continue
		}
		e = verifyKey(ctx, f, old, i)
		if e == nil {
			if s.old >= 0 {
				return slots{}, errUnsupported
			}
			s.old = i
		} else if !errors.Is(e, errKey) {
			return slots{}, e
		}
	}
	if s.old < 0 {
		return slots{}, errKey
	}
	if s.next < 0 {
		return slots{}, errUnsupported
	}
	return s, nil
}
func ChangeKeys(ctx context.Context, p Plan, secret, next []byte) (Receipt, error) {
	if ctx.Value(stepKey{}) == nil || len(secret) == 0 || len(next) < 12 {
		return Receipt{}, errBad
	}
	devices, err := verifiedDevices(ctx, p)
	if err != nil {
		return Receipt{}, err
	}
	defer closeAll(devices)
	paper, e := currentKey()
	if e != nil {
		return Receipt{}, e
	}
	defer clear(paper)
	if bytes.Equal(secret, paper) || bytes.Equal(next, paper) || bytes.Equal(secret, next) {
		return Receipt{}, errBad
	}
	old := secret
	if p.Intent.Action == "recovery" {
		if !validPaper(next) {
			return Receipt{}, errBad
		}
		old = paper
	} else if p.Intent.Action != "passphrase" {
		return Receipt{}, errBad
	}
	var slotsByDisk []slots
	for _, f := range devices {
		if err = verifyKey(ctx, f, secret, -1); err != nil {
			return Receipt{}, err
		}
		if err = verifyKey(ctx, f, paper, -1); err != nil {
			return Receipt{}, err
		}
		s, e := chooseSlots(ctx, f, old, next)
		if e != nil {
			return Receipt{}, e
		}
		slotsByDisk = append(slotsByDisk, s)
	}
	op := ctx.Value(stepKey{}).(*operation)
	trail, e := op.journal.trail(p.ID)
	if e != nil || !trail.same(p) {
		return Receipt{}, errJournal
	}
	for i, pair := range slotsByDisk {
		trail.Slots = append(trail.Slots, slotPair{p.Disks[i].Number, pair.old, pair.next})
	}
	if err := op.journal.saveTrail(trail); err != nil {
		return Receipt{}, err
	}
	if err := finishKeys(ctx, p, devices, slotsByDisk, old, next, false); err != nil {
		return Receipt{}, err
	}
	return op.current, nil
}
func finishKeys(ctx context.Context, p Plan, devices []*os.File, slotsByDisk []slots, old, next []byte, retry bool) error {
	n := 0
	return rotate(ctx, len(devices), func(ctx context.Context, i int, step string) error {
		d := p.Disks[i]
		f := devices[i]
		s := slotsByDisk[i]
		if !blockMatches(f, d) {
			return errBinding
		}
		if id, e := uuidOf(ctx, f); e != nil || id != d.UUID {
			return errBinding
		}
		if err := beforeWrite(ctx, step, d.Number, n*95/(5*len(devices))); err != nil {
			return err
		}
		n++
		switch step {
		case "stage":
			if retry {
				occupied, e := occupiedSlots(ctx, f)
				if e != nil {
					return e
				}
				if occupied[s.next] {
					if e = verifyKey(ctx, f, next, s.next); e != nil {
						return e
					}
					return saveHeader(ctx, f, d.UUID)
				}
			}
			if e := installSlot(ctx, f, old, next, s.next); e != nil {
				return e
			}
			return saveHeader(ctx, f, d.UUID)
		case "verify":
			return verifyKey(ctx, f, next, s.next)
		case "remove":
			if i == 0 && p.Intent.Action == "recovery" {
				if err := clearPaperChecks(); err != nil {
					return err
				}
				if !trustedDir(privateFolder) || file.Save(recoveryFile, next) != nil {
					return errHeader
				}
			}
			if e := verifyKey(ctx, f, next, s.next); e != nil {
				return e
			}
			if retry {
				occupied, e := occupiedSlots(ctx, f)
				if e != nil {
					return e
				}
				if !occupied[s.old] {
					return saveHeader(ctx, f, d.UUID)
				}
			}
			if _, e := volumeTool(ctx, []*os.File{f}, next, crypt, "luksKillSlot", "--key-file=-", volumeFD, strconv.Itoa(s.old)); e != nil {
				return errCrypt
			}
			return saveHeader(ctx, f, d.UUID)
		case "refresh":
			return waitUdev(ctx)
		case "check":
			if bytes.Equal(old, next) {
				occupied, e := occupiedSlots(ctx, f)
				if e != nil || occupied[s.old] {
					return errVerify
				}
			} else if e := verifyKey(ctx, f, old, -1); !errors.Is(e, errKey) {
				return errVerify
			}
			return verifyKey(ctx, f, next, s.next)
		}
		return errBad
	})
}
func readPaper(ctx context.Context, r Request) (Result, error) {
	if len(r.Secret) < 1 {
		return Result{}, errBad
	}
	p, err := verifiedOpen(ctx)
	if err != nil || p.Recovery != "groups" {
		return Result{}, errUnsupported
	}
	inv, err := Scan(ctx, "/")
	if err != nil {
		return Result{}, err
	}
	var members []Disk
	for _, d := range inv.Disks {
		if d.State == "managed" {
			members = append(members, d)
		}
	}
	devices, err := verifiedDevices(ctx, Plan{Disks: members})
	if err != nil {
		return Result{}, err
	}
	defer closeAll(devices)
	key, err := currentKey()
	if err != nil {
		return Result{}, err
	}
	defer clear(key)
	if bytes.Equal(key, r.Secret) {
		return Result{}, errKey
	}
	for _, f := range devices {
		if err = verifyKey(ctx, f, r.Secret, -1); err != nil {
			return Result{}, err
		}
		if err = verifyKey(ctx, f, key, -1); err != nil {
			return Result{}, err
		}
	}
	if r.Op == "testpaper" {
		if r.Index < 1 || r.Index > 8 || !bytes.Equal(key[(r.Index-1)*6:r.Index*6], r.Paper) {
			return Result{}, errors.New("invalid_group")
		}
		return Result{}, file.Save(stateDir+"/manual-check", []byte(time.Now().UTC().Format(time.RFC3339)))
	}
	var groups []string
	for i := 0; i < len(key); i += 6 {
		groups = append(groups, string(key[i:i+6]))
	}
	return Result{Groups: groups}, nil
}
func init() {
	keyAccess = readPaper
	workers["passphrase"] = func(ctx context.Context, p Plan, r Request) error {
		_, e := ChangeKeys(ctx, p, r.Secret, r.Next)
		return e
	}
	workers["recovery"] = func(ctx context.Context, p Plan, r Request) error {
		_, e := ChangeKeys(ctx, p, r.Secret, r.Paper)
		return e
	}
}
