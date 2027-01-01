// Package file saves small files so that a power cut cannot break them.
package file

import (
	"errors"
	"os"
	"path/filepath"
)

// Half is the form of the names of files that are not complete. After a power cut
// one can be left.
const Half = ".new-*"

// Save writes a new file and then gives it the name. After a power cut there is
// the old file or the new one, never a half one. Only we can read it.
func Save(path string, data []byte) (err error) {
	f, err := os.CreateTemp(filepath.Dir(path), Half)
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			os.Remove(f.Name())
		}
	}()
	_, err = f.Write(data)
	if err = errors.Join(err, f.Sync(), f.Close()); err != nil {
		return err
	}
	if err = os.Rename(f.Name(), path); err != nil {
		return err
	}
	d, err := os.Open(filepath.Dir(path))
	if err != nil {
		return err
	}
	defer d.Close()
	return d.Sync()
}
