package look

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

// BlockFacts holds only cached kernel and udev facts. Asking lsblk for the
// filesystem without a udev record can fall back to reading the disk.
type BlockFacts struct {
	Label, PartName                                                            string
	Device, Parent, Number, Serial, WWN, Format, UUID, SubUUID, Table          string
	PartUUID, PartType, PartScheme, PartDisk, PartOffset, PartSize, PartNumber string
	Size, Start, Seq, Writes, Logical, Physical                                uint64
	Partition                                                                  int
	Holders, Mounts, Aliases                                                   []string
	ReadOnly, Incomplete, System                                               bool
}

func (s source) blockFacts(name, parent, path string) BlockFacts {
	b := BlockFacts{Device: name, Parent: parent, Number: s.text(path + "/dev")}
	number := func(field string) uint64 {
		n, err := strconv.ParseUint(s.text(path+"/"+field), 10, 64)
		if err != nil {
			b.Incomplete = true
		}
		return n
	}
	b.Size = number("size") // sysfs uses 512-byte units, also on 4Kn disks.
	b.ReadOnly = number("ro") != 0
	if parent == "" {
		b.Seq = number("diskseq")
		b.Logical = number("queue/logical_block_size")
		b.Physical = number("queue/physical_block_size")
	} else {
		b.Partition = int(number("partition"))
		b.Start = number("start")
	}
	stat := strings.Fields(s.text(path + "/stat"))
	if len(stat) < 11 {
		b.Incomplete = true
	} else {
		// A flush may count as a completed write request even for a
		// read-only XFS probe. Count only sectors written or discarded.
		for _, field := range []int{6, 13} {
			if len(stat) > field {
				n, err := strconv.ParseUint(stat[field], 10, 64)
				if err != nil {
					b.Incomplete = true
				}
				b.Writes += n
			}
		}
	}
	holders, err := os.ReadDir(s.path(path + "/holders"))
	if err != nil {
		b.Incomplete = true
	}
	for _, e := range holders {
		b.Holders = append(b.Holders, e.Name())
	}
	props := map[string]string{}
	data, err := os.ReadFile(s.path("run/udev/data/b" + b.Number))
	if err != nil {
		b.Incomplete = true
	}
	for line := range strings.Lines(string(data)) {
		if alias, ok := strings.CutPrefix(strings.TrimSpace(line), "S:"); ok && strings.HasPrefix(alias, "disk/") {
			b.Aliases = append(b.Aliases, filepath.Join("/dev", alias))
		}
		if k, v, ok := strings.Cut(strings.TrimSpace(line), "="); ok && strings.HasPrefix(k, "E:") {
			props[k[2:]] = v
		}
	}
	slices.Sort(b.Aliases)
	b.Serial = props["ID_SERIAL_SHORT"]
	if b.Serial == "" {
		b.Serial = props["ID_SERIAL"]
	}
	b.WWN = props["ID_WWN_WITH_EXTENSION"]
	if b.WWN == "" {
		b.WWN = props["ID_WWN"]
	}
	b.Format, b.UUID, b.SubUUID = props["ID_FS_TYPE"], props["ID_FS_UUID"], props["ID_FS_UUID_SUB"]
	b.Label, b.PartName = props["ID_FS_LABEL"], props["ID_PART_ENTRY_NAME"]
	b.Table = props["ID_PART_TABLE_TYPE"]
	b.PartUUID = props["ID_PART_ENTRY_UUID"]
	b.PartScheme = props["ID_PART_ENTRY_SCHEME"]
	b.PartDisk = props["ID_PART_ENTRY_DISK"]
	b.PartType = props["ID_PART_ENTRY_TYPE"]
	b.PartOffset = props["ID_PART_ENTRY_OFFSET"]
	b.PartSize = props["ID_PART_ENTRY_SIZE"]
	b.PartNumber = props["ID_PART_ENTRY_NUMBER"]
	return b
}

// Blocks never opens any /dev node. Mounts come from PID 1, since the
// helper's private namespace can hide or duplicate system mounts.
func Blocks(ctx context.Context, root string) (string, []BlockFacts, error) {
	s := source(root)
	boot := s.text("proc/sys/kernel/random/boot_id")
	entries, err := os.ReadDir(s.path("sys/block"))
	if err != nil || boot == "" {
		return "", nil, errors.New("missing kernel facts")
	}
	var result []BlockFacts
	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			return "", nil, err
		}
		name := entry.Name()
		base := "sys/block/" + name
		if _, err := os.Stat(s.path(base + "/device")); err != nil {
			continue
		}
		b := s.blockFacts(name, "", base)
		if b.Size == 0 {
			continue
		}
		result = append(result, b)
		parts, err := os.ReadDir(s.path(base))
		if err != nil {
			return "", nil, err
		}
		for _, part := range parts {
			if !strings.HasPrefix(part.Name(), name) {
				continue
			}
			p := base + "/" + part.Name()
			if _, err := os.Stat(s.path(p + "/partition")); err == nil {
				result = append(result, s.blockFacts(part.Name(), name, p))
			} else if !os.IsNotExist(err) {
				return "", nil, err
			}
		}
	}
	if err := s.blockUsers(result); err != nil {
		return "", nil, err
	}
	return boot, result, nil
}

func (s source) blockUsers(blocks []BlockFacts) error {
	byName := map[string]*BlockFacts{}
	byDev := map[string]*BlockFacts{}
	for i := range blocks {
		b := &blocks[i]
		if b.Number == "" || byDev[b.Number] != nil {
			return errors.New("inconsistent devices")
		}
		byName[b.Device], byDev[b.Number] = b, b
	}
	mark := func(b *BlockFacts, path string, system bool) {
		if b == nil {
			return
		}
		if !slices.Contains(b.Mounts, path) {
			b.Mounts = append(b.Mounts, path)
		}
		b.System = b.System || system
	}
	mnt, err := os.ReadFile(s.path("proc/1/mountinfo"))
	if err != nil {
		return err
	}
	// Resolve virtual devices such as encrypted root, md, LVM and swap
	// through the holders graph without opening their backing disks.
	systemDevices := map[string]bool{}
	hasRoot := false
	for line := range strings.Lines(string(mnt)) {
		before, after, ok := strings.Cut(line, " - ")
		a, b := strings.Fields(before), strings.Fields(after)
		if !ok || len(a) < 6 || len(b) < 3 {
			return errors.New("bad mount table")
		}
		path := unescape(a[4])
		system := path == "/" || path == "/efi" || path == "/boot" || strings.HasPrefix(path, "/boot/")
		hasRoot = hasRoot || path == "/"
		if system {
			systemDevices[a[2]] = true
			systemDevices[filepath.Base(unescape(b[1]))] = true
		}
		mark(byDev[a[2]], path, system)
		if strings.HasPrefix(b[1], "/dev/") {
			mark(byName[filepath.Base(unescape(b[1]))], path, system)
		}
	}
	if !hasRoot {
		return errors.New("no root mount")
	}
	// Btrfs mountinfo names only one member and has a virtual device number.
	for _, id := range s.folders("sys/fs/btrfs") {
		dir := "sys/fs/btrfs/" + id + "/devices"
		members, err := os.ReadDir(s.path(dir))
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return err
		}
		for _, member := range members {
			number := s.text(dir + "/" + member.Name() + "/dev")
			if number == "" {
				return errors.New("unknown Btrfs member")
			}
			mark(byDev[number], "btrfs:"+id, false)
		}
	}
	swaps := strings.Fields(s.text("proc/swaps"))
	if len(swaps) < 5 || swaps[0] != "Filename" || (len(swaps)-5)%5 != 0 {
		return errors.New("bad swap table")
	}
	for i := 5; i < len(swaps); i += 5 {
		if swaps[i+1] == "partition" {
			name := filepath.Base(unescape(swaps[i]))
			systemDevices[name] = true
			mark(byName[name], "swap", true)
		}
	}
	// Protect configured boot and swap devices even while they are inactive.
	for line := range strings.Lines(s.text("etc/fstab")) {
		f := strings.Fields(line)
		if len(f) < 3 || strings.HasPrefix(f[0], "#") {
			continue
		}
		path := unescape(f[1])
		if f[2] != "swap" && path != "/" && path != "/boot" && path != "/efi" && !strings.HasPrefix(path, "/boot/") {
			continue
		}
		want := unescape(strings.Trim(f[0], "\""))
		if strings.HasPrefix(want, "/dev/") {
			// Resolve by-id and by-path symlinks without opening a device.
			if path, e := filepath.EvalSymlinks(s.path(strings.TrimPrefix(want, "/"))); e == nil {
				name := filepath.Base(path)
				systemDevices[name] = true
				mark(byName[name], fmt.Sprintf("fstab:%s", path), true)
			}
		}
		for i := range blocks {
			b := &blocks[i]
			if slices.Contains(b.Aliases, want) || want == "/dev/"+b.Device ||
				b.Label != "" && (want == "LABEL="+b.Label || want == "/dev/disk/by-label/"+b.Label) ||
				b.PartName != "" && (want == "PARTLABEL="+b.PartName || want == "/dev/disk/by-partlabel/"+b.PartName) || b.UUID != "" && (want == "UUID="+b.UUID || want == "/dev/disk/by-uuid/"+b.UUID) || b.PartUUID != "" && (want == "PARTUUID="+b.PartUUID || want == "/dev/disk/by-partuuid/"+b.PartUUID) {
				mark(b, fmt.Sprintf("fstab:%s", path), true)
			}
		}
	}
	for i := range blocks {
		b := &blocks[i]
		seen := map[string]bool{}
		pending := slices.Clone(b.Holders)
		for len(pending) > 0 {
			holder := pending[0]
			pending = pending[1:]
			if seen[holder] {
				continue
			}
			seen[holder] = true
			base := "sys/block/" + holder
			if systemDevices[holder] || systemDevices[s.text(base+"/dev")] || systemDevices[s.text(base+"/dm/name")] {
				mark(b, "system_holder", true)
				break
			}
			entries, _ := os.ReadDir(s.path(base + "/holders"))
			for _, e := range entries {
				pending = append(pending, e.Name())
			}
		}
	}
	return nil
}
