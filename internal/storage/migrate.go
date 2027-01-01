package storage

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"io/fs"
	"os"
	"syscall"
)

type migrationManifest struct {
	Bytes  uint64
	Files  int
	Digest string
}

// Hash content, raw paths, ownership, modes, access attributes, symlink
// targets and hard-link topology separately from the transfer. Inode numbers
// themselves are local to each filesystem.
func migrationDigest(ctx context.Context, root *os.Root) (migrationManifest, error) {
	var m migrationManifest
	links := map[uint64]string{}
	sum := sha256.New()
	err := fs.WalkDir(root.FS(), ".", func(path string, e fs.DirEntry, err error) error {
		if err != nil {
			return errVolume
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if path == "." {
			return nil
		}
		st, err := root.Lstat(path)
		if err != nil {
			return errVolume
		}
		sys := st.Sys().(*syscall.Stat_t)
		attributes, err := migrationAttributes(root, path)
		if err != nil {
			return err
		}
		io.WriteString(sum, identity([]byte(path), st.Mode(), sys.Uid, sys.Gid, attributes))
		m.Files++
		switch {
		case st.IsDir():
		case st.Mode()&os.ModeSymlink != 0:
			to, err := root.Readlink(path)
			if err != nil {
				return errVolume
			}
			io.WriteString(sum, identity([]byte(to)))
		case st.Mode().IsRegular():
			if sys.Nlink > 1 {
				if first, ok := links[sys.Ino]; ok {
					io.WriteString(sum, identity("link", []byte(first)))
					return nil
				}
				links[sys.Ino] = path
			}
			f, err := root.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
			if err != nil {
				return errVolume
			}
			defer f.Close()
			info, err := f.Stat()
			if err != nil || !os.SameFile(st, info) || !info.Mode().IsRegular() {
				return errBinding
			}
			content := sha256.New()
			n, err := io.Copy(content, f)
			if err != nil || n != st.Size() {
				return errVolume
			}
			m.Bytes += uint64(n)
			io.WriteString(sum, identity(n, content.Sum(nil)))
		default:
			return errUnsupported
		}
		return nil
	})
	m.Digest = hex.EncodeToString(sum.Sum(nil))
	return m, err
}

// Reduce cp diagnostics to a fault code. Never log or forward file names.
func copyFailure(message []byte) error {
	for line := range bytes.Lines(message) {
		line = bytes.TrimSpace(line)
		if bytes.HasSuffix(line, []byte(": No space left on device")) || bytes.HasSuffix(line, []byte(": Disk quota exceeded")) {
			return errors.New("space")
		}
	}
	return errors.New("copy_failed")
}
