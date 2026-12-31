package look

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// Disks reads the disks and the storages on them. root is "/", or a folder with
// a copy of the files of a server.
//
// All of this comes from the memory of the kernel and the notes of udev. No disk
// is asked, so a disk that hangs does not stop it.
func Disks(ctx context.Context, root string) (Part[[]Storage], Part[[]Disk]) {
	now := time.Now()
	s := &survey{source: source(root), ids: map[string]string{}}
	disks, err := s.readDisks(ctx)
	if err != nil {
		return newPart[[]Storage](now, nil, err), newPart[[]Disk](now, nil, err)
	}
	storages, err := s.readStorages()
	return newPart(now, storages, err), newPart(now, disks, nil)
}

/* ---------- Where the facts come from ---------- */

// source is the root of the server, or of a copy of it.
type source string

func (s source) path(name string) string { return filepath.Join(string(s), name) }

// text gives a small file without spaces at its ends, or "".
func (s source) text(name string) string {
	b, _ := os.ReadFile(s.path(name))
	return strings.TrimSpace(string(b))
}

func (s source) number(name string) int {
	n, _ := strconv.Atoi(s.text(name))
	return n
}

// folders gives the names of the folders in a folder.
func (s source) folders(name string) []string {
	entries, _ := os.ReadDir(s.path(name))
	var names []string
	for _, e := range entries {
		if e.IsDir() {
			names = append(names, e.Name())
		}
	}
	return names
}

func (s source) lsblk(ctx context.Context) ([]byte, error) {
	if s != "/" {
		return os.ReadFile(s.path("lsblk"))
	}
	cmd := exec.CommandContext(ctx, "lsblk", "--json", "--bytes", "--output", "NAME,KNAME,MAJ:MIN,TYPE,SIZE,MODEL,SERIAL,WWN,ROTA,TRAN,FSTYPE,LABEL,UUID")
	cmd.Env = append(os.Environ(), "LC_ALL=C")
	cmd.WaitDelay = time.Second
	out, err := cmd.Output()
	return out, errors.Join(err, ctx.Err())
}

// space gives the used bytes and the bytes that a normal user can write.
func (s source) space(path string) (used, free uint64, err error) {
	var blocks, left, usable, size uint64
	if s != "/" {
		for line := range strings.Lines(s.text("statfs")) {
			if rest, ok := strings.CutPrefix(line, path+" "); ok {
				_, err = fmt.Sscan(rest, &blocks, &left, &usable, &size)
				return (blocks - left) * size, usable * size, err
			}
		}
		return 0, 0, fs.ErrNotExist
	}
	var st syscall.Statfs_t
	if err := syscall.Statfs(path, &st); err != nil {
		return 0, 0, err
	}
	blocks, left, usable, size = st.Blocks, st.Bfree, st.Bavail, uint64(st.Bsize)
	return (blocks - left) * size, usable * size, nil
}

// btrfsDevice gives the device with this number in a Btrfs, for example "/dev/sda1".
func (s source) btrfsDevice(path string, id int) string {
	if s != "/" {
		for line := range strings.Lines(s.text("btrfs-devices")) {
			if device, ok := strings.CutPrefix(line, strconv.Itoa(id)+" "); ok {
				return strings.TrimSpace(device)
			}
		}
		return ""
	}
	return askBtrfsDevice(path, uint64(id))
}

/* ---------- The devices, from the disk up ---------- */

// block is one line of lsblk: a disk, a partition, or something made of them.
type block struct {
	Name     string   `json:"name"`
	KName    string   `json:"kname"`
	Number   string   `json:"maj:min"`
	Type     string   `json:"type"`
	Size     uint64   `json:"size"`
	Model    string   `json:"model"`
	Serial   string   `json:"serial"`
	WWN      string   `json:"wwn"`
	Rotates  bool     `json:"rota"`
	Way      string   `json:"tran"`
	FSType   string   `json:"fstype"`
	Label    string   `json:"label"`
	UUID     string   `json:"uuid"`
	Children []*block `json:"children"`

	below []*block
}

type survey struct {
	source
	blocks []*block          // each device one time, a disk before its partitions
	ids    map[string]string // of the real disks, by "sda"
}

func (s *survey) readDisks(ctx context.Context) ([]Disk, error) {
	out, err := s.lsblk(ctx)
	if err != nil {
		return nil, fmt.Errorf("lsblk: %w", err)
	}
	var list struct {
		Blocks []*block `json:"blockdevices"`
	}
	if err := json.Unmarshal(out, &list); err != nil {
		return nil, fmt.Errorf("lsblk: %w", err)
	}
	for _, b := range list.Blocks {
		s.add(nil, b)
	}

	disks := []Disk{}
	for _, b := range s.blocks {
		if !s.real(b) {
			continue
		}
		disks = append(disks, Disk{
			ID: cmp.Or(b.WWN, strings.TrimSpace(b.Model+" "+b.Serial), b.KName), Model: b.Model, Serial: b.Serial, Size: b.Size,
			Kind: kind(b), Outside: b.Way == "usb", Locked: closed(b), Device: b.KName,
		})
	}
	slices.SortStableFunc(disks, func(a, b Disk) int {
		return cmp.Or(cmp.Compare(a.Serial, b.Serial), cmp.Compare(a.ID, b.ID), cmp.Compare(a.Device, b.Device))
	})
	// Some cheap cases for disks give each disk the same number.
	times := map[string]int{}
	for i := range disks {
		d := &disks[i]
		if times[d.ID]++; times[d.ID] > 1 {
			d.ID += " " + strconv.Itoa(times[d.ID])
		}
		s.ids[d.Device] = d.ID
	}
	return disks, nil
}

// add keeps each device one time. lsblk shows a RAID below each of its disks.
func (s *survey) add(parent, b *block) {
	i := slices.IndexFunc(s.blocks, func(x *block) bool { return x.KName == b.KName })
	if i < 0 {
		i = len(s.blocks)
		s.blocks = append(s.blocks, b)
	}
	known := s.blocks[i]
	if parent != nil && !slices.Contains(known.below, parent) {
		known.below = append(known.below, parent)
	}
	for _, c := range b.Children {
		s.add(known, c)
	}
}

// real: a disk that a person can touch, and not a part of the memory, an empty
// card reader or the hidden boot parts of a card.
func (s *survey) real(b *block) bool {
	if b.Type != "disk" || b.Size == 0 || strings.HasPrefix(b.KName, "mmcblk") && strings.Contains(b.KName, "boot") {
		return false
	}
	_, err := os.Stat(s.path("sys/block/" + b.KName + "/device"))
	return err == nil
}

func kind(b *block) string {
	switch {
	case strings.HasPrefix(b.KName, "mmcblk"):
		return "card"
	case b.Way == "nvme" || strings.HasPrefix(b.KName, "nvme"):
		return "nvme"
	case b.Rotates:
		return "hdd"
	default:
		return "ssd"
	}
}

// closed: somewhere on this device is LUKS that nobody opened.
func closed(b *block) bool {
	return b.FSType == "crypto_LUKS" && len(b.Children) == 0 || slices.ContainsFunc(b.Children, closed)
}

/* ---------- The storages ---------- */

type mount struct{ number, path, kind, device, options string }

func (s *survey) readStorages() ([]Storage, error) {
	text, err := os.ReadFile(s.path("proc/self/mountinfo"))
	if err != nil {
		return nil, err
	}
	groups := map[string][]mount{}
	tops := map[string]*block{}
	for _, m := range mounts(string(text)) {
		id, top := s.find(m)
		if id == "" {
			continue
		}
		groups[id] = append(groups[id], m)
		tops[id] = cmp.Or(tops[id], top)
	}
	fstab := s.fstab()
	storages := []Storage{}
	for id, group := range groups {
		one, err := s.storage(id, group, tops[id], fstab)
		if err != nil {
			return nil, err
		}
		storages = append(storages, one)
	}
	slices.SortFunc(storages, func(a, b Storage) int {
		if a.System != b.System {
			return map[bool]int{false: -1, true: 1}[a.System]
		}
		return cmp.Compare(a.Path, b.Path)
	})
	return storages, nil
}

// mounts reads /proc/self/mountinfo. Only the file systems for files of people
// count. A mount hides an older one on the same path.
func mounts(text string) []mount {
	var all []mount
	for line := range strings.Lines(text) {
		first, last, ok := strings.Cut(line, " - ")
		a, b := strings.Fields(first), strings.Fields(last)
		if !ok || len(a) < 6 || len(b) < 3 {
			continue
		}
		m := mount{number: a[2], path: unescape(a[4]), kind: b[0], device: unescape(b[1]), options: b[2]}
		all = slices.DeleteFunc(all, func(old mount) bool { return old.path == m.path })
		all = append(all, m)
	}
	return slices.DeleteFunc(all, func(m mount) bool {
		boot := m.path == "/boot" || strings.HasPrefix(m.path, "/boot/") || m.path == "/efi"
		return boot || !slices.Contains([]string{"btrfs", "ext4", "xfs"}, m.kind)
	})
}

// unescape turns "\040" into a space.
func unescape(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' && i+3 < len(s) {
			if n, err := strconv.ParseUint(s[i+1:i+4], 8, 8); err == nil {
				b.WriteByte(byte(n))
				i += 3
				continue
			}
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

// find gives the UUID of the file system and a device below it. A file system
// that is not on a disk that we know has no ID: a file as a disk, or a disk that
// was pulled out.
func (s *survey) find(m mount) (id string, top *block) {
	for _, b := range s.blocks {
		if strings.TrimSpace(b.Number) == m.number && m.kind != "btrfs" || s.device(m.device) == b {
			top = b
			break
		}
	}
	if top != nil && len(s.stack(top).disks) == 0 {
		return "", nil
	}
	if top != nil && top.UUID != "" {
		return top.UUID, top
	}
	if m.kind == "btrfs" { // the device of the mount can be the one that is gone
		for _, uuid := range s.folders("sys/fs/btrfs") {
			i := slices.IndexFunc(s.blocks, func(b *block) bool { return b.UUID == uuid })
			if _, err := os.Lstat(s.path("sys/fs/btrfs/" + uuid + "/devices/" + filepath.Base(m.device))); err == nil && i >= 0 {
				return uuid, s.blocks[i]
			}
		}
	}
	if top != nil {
		return m.path, top
	}
	return "", nil
}

// device finds "/dev/sda1" or "/dev/mapper/data".
func (s *survey) device(path string) *block {
	for _, b := range s.blocks {
		if path == "/dev/"+b.KName || path == "/dev/mapper/"+b.Name {
			return b
		}
	}
	return nil
}

func (s *survey) storage(id string, group []mount, top *block, fstab map[string]string) (Storage, error) {
	slices.SortFunc(group, func(a, b mount) int {
		return cmp.Or(cmp.Compare(len(a.path), len(b.path)), cmp.Compare(a.path, b.path))
	})
	m := group[0]
	used, free, err := s.space(m.path)
	if err != nil {
		return Storage{}, fmt.Errorf("the space of %s: %w", m.kind, err)
	}
	one := Storage{ID: id, Name: top.Label, Path: m.path, Kind: m.kind, Used: used, Free: free, System: m.path == "/"}
	if one.Name == "" && !one.System {
		one.Name = filepath.Base(m.path)
	}
	one.ReadOnly = option(m.options, "ro")
	for _, g := range group {
		if options, ok := fstab[g.path]; ok {
			one.Fixed = true
			one.ReadOnly = one.ReadOnly && !option(options, "ro")
		}
	}

	below := s.stack(top)
	if m.kind == "btrfs" {
		below = s.btrfs(id, top)
		one.Faults = s.faults(id, m.path)
	} else {
		below.layers = append(below.layers, m.kind)
	}
	one.Spare, one.Layers, one.Disks = below.spare, below.layers, below.disks
	one.Have, one.Want = len(below.works), len(below.works)+below.missing
	one.Work, one.Done = below.work, below.done
	slices.Sort(one.Disks)
	return one, nil
}

func option(list, name string) bool { return slices.Contains(strings.Split(list, ","), name) }

// fstab gives the options of each path in /etc/fstab.
func (s *survey) fstab() map[string]string {
	options := map[string]string{}
	for line := range strings.Lines(s.text("etc/fstab")) {
		if f := strings.Fields(line); len(f) >= 3 && !strings.HasPrefix(f[0], "#") {
			options[unescape(f[1])] = strings.Join(f[3:min(4, len(f))], "")
		}
	}
	return options
}

/* ---------- How many disks can stop ---------- */

// stack is a layer with all layers below it.
type stack struct {
	spare   int      // how many disks can stop now without a loss. -1: not known
	disks   []string // all disks, also one that is not complete yet
	works   []string // the complete ones
	missing int
	layers  []string
	work    string
	done    float64
}

const unknown = -1

func (s *survey) stack(b *block) stack {
	if id, ok := s.ids[b.KName]; ok {
		return stack{disks: []string{id}, works: []string{id}}
	}
	if level := s.text("sys/block/" + b.KName + "/md/level"); level != "" {
		return s.md(b, level)
	}
	var members []stack
	for _, x := range b.below {
		members = append(members, s.stack(x))
	}
	switch b.Type {
	case "part":
		return combine(0, 1, members, nil)
	case "crypt":
		return combine(0, 1, members, nil).with("LUKS")
	case "lvm":
		// A volume on other volumes keeps copies or snapshots by itself.
		if slices.ContainsFunc(b.below, func(x *block) bool { return x.Type == "lvm" }) {
			return combine(unknown, len(members), members, nil).with("LVM")
		}
		return combine(0, len(members), members, nil).with("LVM")
	default:
		return combine(unknown, len(members), members, nil)
	}
}

func (st stack) with(layer string) stack {
	st.layers = append(st.layers, layer)
	return st
}

// combine puts a layer on its members. own is how many of them can stop, want is
// how many there should be. A member in half is there, but not complete.
func combine(own, want int, members, half []stack) stack {
	var top stack
	weakest, twice := -1, false
	for _, m := range members {
		if len(m.disks) == 0 {
			continue
		}
		want--
		if weakest < 0 || m.spare < weakest {
			weakest = m.spare
		}
		if m.spare == unknown {
			own = unknown
		}
		twice = twice || slices.ContainsFunc(m.disks, func(d string) bool { return slices.Contains(top.disks, d) })
		top.works = union(top.works, m.works)
		top.take(m)
	}
	for _, m := range half {
		top.take(m)
	}
	top.missing += max(want, 0)
	switch {
	case own == unknown:
		top.spare = unknown
	case weakest < 0, own > 0 && twice: // nothing is there, or two copies are on one disk
		top.spare = 0
	default:
		top.spare = max(0, (own-max(want, 0)+1)*(weakest+1)-1)
	}
	return top
}

func (st *stack) take(m stack) {
	st.disks = union(st.disks, m.disks)
	st.layers = union(st.layers, m.layers)
	st.missing += m.missing
	if m.work != "" && (st.work == "" || m.work == "copy") {
		st.work, st.done = m.work, m.done
	}
}

func union(a, b []string) []string {
	for _, x := range b {
		if !slices.Contains(a, x) {
			a = append(a, x)
		}
	}
	return a
}

func (s *survey) md(b *block, level string) stack {
	dir := "sys/block/" + b.KName + "/md/"
	want := s.number(dir + "raid_disks")
	own := map[string]int{"raid1": want - 1, "raid0": 0, "linear": 0, "raid4": 1, "raid5": 1, "raid10": 1, "raid6": 2}
	n, ok := own[level]
	if !ok {
		n = unknown
	}
	var good, half []stack
	for _, x := range b.below {
		if option(s.text(dir+"dev-"+x.KName+"/state"), "in_sync") {
			good = append(good, s.stack(x))
		} else {
			half = append(half, s.stack(x))
		}
	}
	top := combine(n, want, good, half).with("md " + strings.Replace(level, "raid", "RAID ", 1))
	switch s.text(dir + "sync_action") {
	case "recover", "resync":
		top.work = "copy"
	case "check", "repair":
		top.work = "check"
	default:
		return top
	}
	top.done = 0
	var part, all float64
	if _, err := fmt.Sscanf(s.text(dir+"sync_completed"), "%g / %g", &part, &all); err == nil && all > 0 {
		top.done = part / all
	}
	return top
}

var btrfsOwn = map[string]int{"single": 0, "dup": 0, "raid0": 0, "raid1": 1, "raid10": 1, "raid5": 1, "raid1c3": 2, "raid6": 2, "raid1c4": 3}

// btrfs keeps copies by itself. Its lists (metadata) can have fewer copies than
// the files, and without the lists the files are lost too. So the smallest counts.
func (s *survey) btrfs(uuid string, top *block) stack {
	dir := "sys/fs/btrfs/" + uuid
	own, word := unknown, ""
	for i, group := range []string{"data", "mixed", "metadata", "system"} {
		for _, profile := range s.folders(dir + "/allocation/" + group) {
			if s.text(dir+"/allocation/"+group+"/"+profile+"/total_bytes") == "0" {
				continue
			}
			n, ok := btrfsOwn[profile]
			if !ok {
				good, half := s.members(uuid, top)
				return combine(unknown, len(good), good, half).with("Btrfs " + profile)
			}
			if i < 2 && (word == "" || n < btrfsOwn[word]) {
				word = profile
			}
			if own == unknown || n < own {
				own = n
			}
		}
	}
	if word == "single" || word == "dup" {
		word = ""
	}
	want := 0
	for _, id := range s.folders(dir + "/devinfo") {
		if id != "0" { // 0 is the new disk while Btrfs changes one
			want++
		}
	}
	good, half := s.members(uuid, top)
	return combine(own, max(want, 1), good, half).with(strings.TrimSpace("Btrfs " + word))
}

// members gives the devices that Btrfs uses, and the ones with this UUID that it
// does not use: a disk that came back holds old files.
func (s *survey) members(uuid string, top *block) (good, half []stack) {
	for _, b := range s.blocks {
		if b != top && (b.FSType != "btrfs" || b.UUID != uuid) {
			continue
		}
		if _, err := os.Lstat(s.path("sys/fs/btrfs/" + uuid + "/devices/" + b.KName)); err == nil {
			good = append(good, s.stack(b))
		} else {
			half = append(half, s.stack(b))
		}
	}
	return good, half
}

// faults are counted by Btrfs since somebody set the numbers back. Only a device
// on one disk says which disk it was.
func (s *survey) faults(uuid, path string) map[string]uint64 {
	dir := "sys/fs/btrfs/" + uuid + "/devinfo/"
	var faults map[string]uint64
	for _, id := range s.folders(dir) {
		var sum uint64
		for line := range strings.Lines(s.text(dir + id + "/error_stats")) {
			if f := strings.Fields(line); len(f) == 2 {
				n, _ := strconv.ParseUint(f[1], 10, 64)
				sum += n
			}
		}
		if sum == 0 {
			continue
		}
		disk := ""
		n, _ := strconv.Atoi(id)
		if b := s.device(s.btrfsDevice(path, n)); b != nil {
			if disks := s.stack(b).disks; len(disks) == 1 {
				disk = disks[0]
			}
		}
		if faults == nil {
			faults = map[string]uint64{}
		}
		faults[disk] += sum
	}
	return faults
}
