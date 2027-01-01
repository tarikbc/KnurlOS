package storage

import (
	"context"
	"encoding/binary"
	"errors"
	"os"
	"slices"
	"time"
)

func Keep(ctx context.Context, p Plan) (Receipt, error) {
	return KeepWithSecret(ctx, p, nil)
}

func KeepWithSecret(ctx context.Context, p Plan, secret []byte) (Receipt, error) {
	if p.Intent.Action != "keep" {
		return Receipt{}, errBad
	}
	if _, err := volumeWorker(ctx, p, secret); err != nil {
		return Receipt{}, err
	}
	if err := checkpoint(ctx, "verifying", "keep", 1, 90); err != nil {
		return Receipt{}, err
	}
	return Receipt{ID: p.ID, Actor: p.Actor, Action: p.Intent.Action, Phase: "complete", Step: "keep", Progress: 100, At: time.Now().UTC()}, nil
}

func selectedFolders(root *os.Root, before PreviewResult, uuid string, ids []string) ([]string, error) {
	if _, err := root.Lstat("knurlos"); !errors.Is(err, os.ErrNotExist) || slices.Contains(before.Warnings, "collision") {
		return nil, errCollision
	}
	if len(ids) == 0 {
		return nil, nil
	}
	entries, err := readTop(root)
	if err != nil {
		return nil, err
	}
	var selected []string
	for _, name := range entries {
		st, err := root.Lstat(name)
		if err != nil {
			return nil, errBinding
		}
		if !st.IsDir() {
			continue
		}
		id := folderID(name, uuid, st)
		if slices.Contains(ids, id) && slices.ContainsFunc(before.Folders, func(f Folder) bool { return f.ID == id }) {
			selected = append(selected, name)
		}
	}
	if len(selected) != len(ids) {
		return nil, errBinding
	}
	return selected, nil
}

// Linux POSIX access ACL xattr v2. Entries are sorted by tag and qualifier.
// Default ACLs, file owners and descendants remain untouched.
type aclEntry struct {
	Tag, Perm uint16
	ID        uint32
}

const (
	noID          = ^uint32(0)
	tagOwner      = 1
	tagUser       = 2
	tagGroup      = 4
	tagNamedGroup = 8
	tagMask       = 16
	tagOther      = 32
)

func encodeACL(entries []aclEntry) []byte {
	data := make([]byte, 4+8*len(entries))
	le := binary.LittleEndian
	le.PutUint32(data, 2)
	for i, e := range entries {
		pos := 4 + 8*i
		le.PutUint16(data[pos:], e.Tag)
		le.PutUint16(data[pos+2:], e.Perm)
		le.PutUint32(data[pos+4:], e.ID)
	}
	return data
}

func decodeACL(data []byte) ([]aclEntry, error) {
	le := binary.LittleEndian
	if len(data) < 28 || len(data) > 65528 || len(data)%8 != 4 || le.Uint32(data) != 2 {
		return nil, errAccess
	}
	var entries []aclEntry
	var last aclEntry
	var tags uint16
	for off := 4; off < len(data); off += 8 {
		e := aclEntry{le.Uint16(data[off:]), le.Uint16(data[off+2:]), le.Uint32(data[off+4:])}
		named := e.Tag == tagUser || e.Tag == tagNamedGroup
		if e.Tag == 0 || e.Tag > 32 || e.Tag&(e.Tag-1) != 0 || e.Perm > 7 || named != (e.ID != noID) || e.Tag < last.Tag || e.Tag == last.Tag && e.ID <= last.ID {
			return nil, errAccess
		}
		tags |= e.Tag
		last = e
		entries = append(entries, e)
	}
	const base = tagOwner | tagGroup | tagOther
	if tags&base != base || tags&(tagUser|tagNamedGroup) != 0 && tags&tagMask == 0 {
		return nil, errAccess
	}
	return entries, nil
}

func addACL(old []byte, mode uint32, gid uint32) ([]byte, error) {
	if gid == 0 || gid == noID {
		return nil, errAccess
	}
	entries := []aclEntry{{tagOwner, uint16(mode >> 6 & 7), noID}, {tagGroup, uint16(mode >> 3 & 7), noID}, {tagOther, uint16(mode & 7), noID}}
	if len(old) != 0 {
		var err error
		entries, err = decodeACL(old)
		if err != nil {
			return nil, err
		}
	}
	const rights = 5 // read and traverse, no write
	var mask uint16 = 7
	hasMask := false
	for _, e := range entries {
		if e.Tag == tagNamedGroup && e.ID == gid {
			return nil, errAccess
		}
		if e.Tag == tagMask {
			mask = e.Perm
			hasMask = true
		}
	}
	var out []aclEntry
	added := false
	for _, e := range entries {
		if !added && (e.Tag > tagNamedGroup || e.Tag == tagNamedGroup && e.ID > gid) {
			out = append(out, aclEntry{tagNamedGroup, rights, gid})
			added = true
		}
		switch e.Tag {
		case tagUser, tagGroup, tagNamedGroup:
			if e.Perm&mask != e.Perm&(mask|rights) {
				return nil, errAccess
			}
		case tagMask:
			e.Perm |= rights
		case tagOther:
			if !hasMask {
				out = append(out, aclEntry{tagMask, uint16(mode>>3&7) | rights, noID})
			}
		}
		out = append(out, e)
	}
	return encodeACL(out), nil
}
