package storage

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"

	"github.com/tarikbc/KnurlOS/internal/file"
	"golang.org/x/sys/unix"
)

const accessAttribute = "system.posix_acl_access"

type keepManifest struct {
	ID, Volume string
	Folders    []accessChange
}

type accessChange struct {
	ID             string
	Inode          uint64
	UID, GID, Mode uint32
	Before, After  []byte
	name           string
}

func accessGroup() (uint32, error) {
	b, err := os.ReadFile("/etc/group")
	if err != nil {
		return 0, errAccess
	}
	for line := range strings.Lines(string(b)) {
		p := strings.Split(strings.TrimSpace(line), ":")
		if len(p) == 4 && p[0] == "knurlos-files" {
			gid, err := strconv.ParseUint(p[2], 10, 32)
			if err == nil && gid != 0 {
				return uint32(gid), nil
			}
		}
	}
	return 0, errAccess
}

func readAccess(f *os.File) ([]byte, error) {
	buf := make([]byte, 65536)
	n, err := unix.Fgetxattr(int(f.Fd()), accessAttribute, buf)
	if errors.Is(err, unix.ENODATA) {
		return nil, nil
	}
	if err != nil {
		return nil, errAccess
	}
	return bytes.Clone(buf[:n]), nil
}

func prepareKeep(root *os.Root, result PreviewResult, uuid string, p Plan) (keepManifest, error) {
	m := keepManifest{ID: p.ID, Volume: uuid}
	names, err := selectedFolders(root, result, uuid, p.Intent.Folders)
	if err != nil || len(names) == 0 {
		return m, err
	}
	gid, err := accessGroup()
	if err != nil {
		return m, err
	}
	for _, name := range names {
		f, err := root.OpenFile(name, unix.O_NOFOLLOW|unix.O_DIRECTORY|unix.O_NONBLOCK|unix.O_RDONLY, 0)
		if err != nil {
			return m, errBinding
		}
		st, err := f.Stat()
		acl, readErr := readAccess(f)
		f.Close()
		if err != nil || readErr != nil {
			return m, errAccess
		}
		sys := st.Sys().(*syscall.Stat_t)
		if sys.Gid == gid {
			return m, errAccess
		}
		after, err := addACL(acl, sys.Mode, gid)
		if err != nil {
			return m, err
		}
		m.Folders = append(m.Folders, accessChange{ID: folderID(name, uuid, st), name: name, Inode: sys.Ino, UID: sys.Uid, GID: sys.Gid, Mode: sys.Mode, Before: acl, After: after})
	}
	return m, nil
}

func (m keepManifest) save() error {
	b, err := json.Marshal(m)
	if err != nil || !jobID.MatchString(m.ID) || file.Save(filepath.Join(stateDir, "keep-"+m.ID), b) != nil {
		return errJournal
	}
	return nil
}

func (change accessChange) matches(f *os.File, after bool) bool {
	st, err := f.Stat()
	if err != nil {
		return false
	}
	sys := st.Sys().(*syscall.Stat_t)
	if sys.Ino != change.Inode || sys.Uid != change.UID || sys.Gid != change.GID {
		return false
	}
	expected, mode := change.Before, change.Mode
	if after {
		expected = change.After
		mode |= 050
	}
	acl, err := readAccess(f)
	return err == nil && sys.Mode == mode && bytes.Equal(acl, expected)
}

func (change accessChange) restore(f *os.File) bool {
	if !change.matches(f, true) {
		return false
	}
	var err error
	if change.Before == nil {
		// Removing an extended ACL alone keeps its mask as the mode group.
		// A minimal ordinary ACL restores the original owning group's bits.
		mode := change.Mode
		base := encodeACL([]aclEntry{{tagOwner, uint16(mode >> 6 & 7), noID}, {tagGroup, uint16(mode >> 3 & 7), noID}, {tagOther, uint16(mode & 7), noID}})
		err = unix.Fsetxattr(int(f.Fd()), accessAttribute, base, 0)
	} else {
		err = unix.Fsetxattr(int(f.Fd()), accessAttribute, change.Before, 0)
	}
	return err == nil && f.Sync() == nil && change.matches(f, false)
}

func (m keepManifest) apply(ctx context.Context, root *os.Root) (result error) {
	dir, err := root.Open(".")
	if err != nil {
		return errVolume
	}
	defer dir.Close()
	if _, err := root.Lstat("knurlos"); !errors.Is(err, os.ErrNotExist) {
		return errCollision
	}
	var opened []*os.File
	for _, c := range m.Folders {
		f, err := root.OpenFile(c.name, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
		if err != nil {
			return errBinding
		}
		defer f.Close()
		st, err := f.Stat()
		if err != nil || folderID(c.name, m.Volume, st) != c.ID || !c.matches(f, false) {
			return errBinding
		}
		opened = append(opened, f)
	}
	if ctx.Err() != nil {
		return errVolume
	}
	if err := root.Mkdir("knurlos", 0700); err != nil {
		return errCollision
	}
	created, err := root.Lstat("knurlos")
	if err != nil || !created.IsDir() || created.Mode().Perm() != 0700 {
		return errAttention
	}
	done := 0
	defer func() {
		if result == nil {
			return
		}
		for i := done - 1; i >= 0; i-- {
			if !m.Folders[i].restore(opened[i]) {
				result = errAttention
			}
		}
		// Never remove a replaced or populated directory.
		st, err := root.Lstat("knurlos")
		if err != nil || !os.SameFile(st, created) || st.Mode() != created.Mode() || st.ModTime() != created.ModTime() ||
			unix.Unlinkat(int(dir.Fd()), "knurlos", unix.AT_REMOVEDIR) != nil || dir.Sync() != nil {
			result = errAttention
		}
	}()
	for i, c := range m.Folders {
		if ctx.Err() != nil || !c.matches(opened[i], false) {
			return errBinding
		}
		if unix.Fsetxattr(int(opened[i].Fd()), accessAttribute, c.After, 0) != nil {
			return errAccess
		}
		done++
		if opened[i].Sync() != nil || !c.matches(opened[i], true) {
			return errAccess
		}
	}
	if dir.Sync() != nil || ctx.Err() != nil {
		return errVolume
	}
	for i, c := range m.Folders {
		st, err := root.Lstat(c.name)
		if err != nil || st.Sys().(*syscall.Stat_t).Ino != c.Inode || !c.matches(opened[i], true) {
			return errBinding
		}
	}
	st, err := root.Lstat("knurlos")
	if err != nil || !os.SameFile(st, created) || st.Mode() != created.Mode() {
		return errBinding
	}
	return nil
}
