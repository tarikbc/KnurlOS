package storage

import (
	"github.com/tarikbc/KnurlOS/internal/file"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

func previewMarker(dir string, p Plan, d Disk) string {
	return filepath.Join(dir, "inspected-"+identity(p.Actor, d.ID))
}
func markPreview(dir string, p Plan, d Disk) error {
	if p.Actor == 0 || d.binding == "" {
		return errBinding
	}
	return file.Save(previewMarker(dir, p, d), []byte(identity(d.binding, d.UUID, p.Intent.Revision, d.Format)))
}
func checkedExisting(dir string, p Plan) bool {
	if p.Intent.Action != "create" {
		return true
	}
	for _, d := range p.Disks {
		if d.State == "blank" {
			continue
		}
		if d.State != "kept" || d.binding == "" {
			return false
		}
		path := previewMarker(dir, p, d)
		st, err := os.Lstat(path)
		if err != nil || !st.Mode().IsRegular() || st.Size() != 64 || time.Since(st.ModTime()) > 15*time.Minute || time.Since(st.ModTime()) < 0 {
			return false
		}
		data, e := os.ReadFile(path)
		if e != nil || string(data) != identity(d.binding, d.UUID, p.Intent.Revision, d.Format) {
			return false
		}
	}
	return true
}
func supportsLayout(features []string) bool { return slices.Contains(features, "block-group-tree") }
func wholeTree(id, subvolumes []byte) bool {
	return strings.TrimSpace(string(id)) == "5" && len(subvolumes) == 0
}

func folderProof(root *os.Root, dir string, p Plan, uuid string) (string, string, error) {
	st, e := root.Lstat("knurlos")
	if e != nil || !st.IsDir() || st.Mode().Perm() != 0700 || len(p.Disks) == 0 {
		return "", "", errCollision
	}
	ids := make([]string, 0, len(p.Disks))
	for _, d := range p.Disks {
		ids = append(ids, d.ID)
	}
	slices.Sort(ids)
	path := filepath.Join(dir, "kept-"+identity(uuid, ids))
	return path, folderID("knurlos", uuid, st), nil
}
func rememberFolder(root *os.Root, dir string, p Plan, uuid string) error {
	path, value, err := folderProof(root, dir, p, uuid)
	if err != nil {
		return err
	}
	return file.Save(path, []byte(value))
}
func ownedFolder(root *os.Root, dir string, p Plan, uuid string) bool {
	path, value, err := folderProof(root, dir, p, uuid)
	if err != nil {
		return false
	}
	b, err := os.ReadFile(path)
	return err == nil && string(b) == value
}

func repairReady(registered, checked int, profile, damage bool) bool {
	return registered >= 2 && checked == registered-1 && profile && !damage
}
func shouldSaveSettings(recovery string) bool { return recovery == "groups" }
