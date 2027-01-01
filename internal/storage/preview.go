package storage

import (
	"cmp"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"os"
	"slices"
	"strings"
	"syscall"
	"unicode"
	"unicode/utf8"
)

var (
	errProbe     = errors.New("unrecognized")
	errReplay    = errors.New("dirty")
	errCollision = errors.New("collision")
	errAccess    = errors.New("permissions")
	errVolume    = errors.New("preview_unavailable")
)

func Preview(ctx context.Context, p Plan, secret []byte) (PreviewResult, error) {
	if p.Intent.Action != "preview" {
		return PreviewResult{}, errBad
	}
	return volumeWorker(ctx, p, secret)
}

func previewOptions(format string) (string, error) {
	replay := map[string]string{"ext4": "noload", "xfs": "norecovery", "btrfs": "nologreplay"}[format]
	if replay == "" {
		return "", errUnsupported
	}
	return "ro,nodev,nosuid,noexec,noatime," + replay, nil
}

func ext4Clean(dev io.ReaderAt) bool {
	var b [1024]byte
	if _, err := dev.ReadAt(b[:], 1024); err != nil {
		return false
	}
	u16 := binary.LittleEndian.Uint16
	u32 := binary.LittleEndian.Uint32
	// Require a valid, clean ext superblock. Refuse recovery, an external
	// journal device or pending orphan cleanup even when the clean bit is set.
	return u16(b[56:]) == 0xef53 && u16(b[58:]) == 1 && u32(b[96:])&12 == 0 && u32(b[228:]) == 0 && u32(b[232:]) == 0
}

// Sampling establishes only a candidate. Never use it as evidence that
// there are no user files elsewhere on the device.
func zeroSamples(dev io.ReaderAt, size uint64) bool {
	const sample = 1 << 20
	if size < 2*sample || size > 1<<63-1 {
		return false
	}
	buf := make([]byte, sample)
	defer clear(buf)
	for _, pos := range []uint64{0, size / 4, size / 2, size / 4 * 3, size - sample} {
		if _, err := dev.ReadAt(buf, int64(pos)); err != nil {
			return false
		}
		for _, b := range buf {
			if b != 0 {
				return false
			}
		}
	}
	return true
}

const maxFolders = 128

func listFolders(root *os.Root, format, uuid string) (PreviewResult, error) {
	result := PreviewResult{Format: format, Folders: []Folder{}, Features: []string{"keep"}, Warnings: []string{}}
	if format == "btrfs" {
		result.Features = append(result.Features, "snapshots")
	}
	if _, err := root.Lstat("knurlos"); err == nil {
		result.Features = []string{}
		result.Warnings = append(result.Warnings, "collision")
	} else if !errors.Is(err, os.ErrNotExist) {
		return result, errVolume
	}
	entries, err := readTop(root)
	if err != nil {
		return result, err
	}
	if len(entries) > 1024 {
		result.Warnings = append(result.Warnings, "truncated")
		entries = entries[:1024]
	}
	for _, name := range entries {
		if name == "knurlos" || name == "lost+found" {
			continue
		}
		info, err := root.Lstat(name)
		if err != nil {
			return result, errVolume
		}
		if !info.IsDir() {
			continue
		}
		if len(result.Folders) == maxFolders {
			if !slices.Contains(result.Warnings, "truncated") {
				result.Warnings = append(result.Warnings, "truncated")
			}
			break
		}
		display := strings.Map(func(r rune) rune {
			if unicode.IsControl(r) || unicode.In(r, unicode.Cf, unicode.Zl, unicode.Zp) {
				return utf8.RuneError
			}
			return r
		}, name)
		result.Folders = append(result.Folders, Folder{ID: folderID(name, uuid, info), Name: display})
	}
	slices.SortFunc(result.Folders, func(a, b Folder) int { return cmp.Or(cmp.Compare(a.Name, b.Name), cmp.Compare(a.ID, b.ID)) })
	return result, nil
}

// Use raw names only inside this process. os.Root confines all lookups.
// Readdirnames never opens a FIFO, symlink or device in the filesystem.
func readTop(root *os.Root) ([]string, error) {
	dir, err := root.Open(".")
	if err != nil {
		return nil, errVolume
	}
	defer dir.Close()
	names, err := dir.Readdirnames(1025)
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, errVolume
	}
	return names, nil
}

func folderID(name, uuid string, info os.FileInfo) string {
	st := info.Sys().(*syscall.Stat_t)
	return identity(uuid, []byte(name), st.Ino, st.Uid, st.Gid, info.Mode(), info.ModTime().UnixNano())
}
