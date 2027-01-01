package storage

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"syscall"
	"time"

	"github.com/tarikbc/KnurlOS/internal/look"
	"github.com/tarikbc/KnurlOS/internal/unlock"
)

var (
	diskUUID      = regexp.MustCompile("^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$")
	kernelName    = regexp.MustCompile("^(sd[a-z]+|vd[a-z]+|xvd[a-z]+|nvme[0-9]+n[0-9]+|mmcblk[0-9]+)(p?[0-9]+)?$")
	diskNumber    = regexp.MustCompile("^[0-9]+:[0-9]+$")
	opaqueID      = regexp.MustCompile("^[a-f0-9]{64}$")
	missingMember = regexp.MustCompile("^missing-[1-9][0-9]{0,2}$")
	errBinding    = errors.New("stale")
	errSelection  = errors.New("invalid_selection")
	errInventory  = errors.New("inventory_unavailable")
)

const candidatePath = runtimePath
const memberFormat = "linux_raid_member"

func identity(parts ...any) string {
	data, _ := json.Marshal(parts)
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// Scan reads only kernel state, the udev cache and root's local records. It
// never probes a block device, even when a cached signature is missing.
func Scan(ctx context.Context, root string) (Inventory, error) {
	boot, blocks, err := look.Blocks(ctx, root)
	if err != nil || !diskUUID.MatchString(boot) {
		return Inventory{}, errInventory
	}
	registration, err := unlock.Registration(root)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return Inventory{}, err
	}
	registered := registration.Members
	now := time.Now()
	inv := Inventory{BootID: boot, Disks: []Disk{}}
	disks := map[string]look.BlockFacts{}
	children := map[string][]look.BlockFacts{}
	serial, wwn, labels := map[string]int{}, map[string]int{}, map[string]int{}
	uuid, partID, subID := map[string]int{}, map[string]int{}, map[string]int{}
	numbers := map[string]int{}
	reserved := map[int]bool{}
	for _, r := range registered {
		reserved[r.Number] = true
	}
	nextNumber := 1
	for i := range blocks {
		b := &blocks[i]
		if b.Parent != "" {
			children[b.Parent] = append(children[b.Parent], *b)
		} else {
			disks[b.Device] = *b
			for _, r := range registered {
				if r.Serial == b.Serial {
					numbers[b.Device] = r.Number
					break
				}
			}
			if numbers[b.Device] == 0 {
				for reserved[nextNumber] {
					nextNumber++
				}
				numbers[b.Device] = nextNumber
				nextNumber++
			}
			serial[b.Serial]++
			wwn[b.WWN]++
			labels[suffix(b.Serial)]++
		}
		uuid[b.UUID]++
		partID[b.PartUUID]++
		subID[b.SubUUID]++
	}
	// Missing members still appear beside candidates in a replacement
	// review. Include their labels in the ambiguity check.
	for _, r := range registered {
		if serial[r.Serial] == 0 {
			labels[suffix(r.Serial)]++
		}
	}
	// Omit write counters for disks with permanent writers. Include counters
	// for unmounted candidates to invalidate their inspection after any write.
	for i := range blocks {
		b := &blocks[i]
		if len(children[b.Device]) != 0 || len(b.Mounts) != 0 || len(b.Holders) != 0 || b.System {
			b.Writes = 0
		}
	}
	for _, b := range blocks {
		p := b
		if b.Parent != "" {
			p = disks[b.Parent]
			p.Writes = 0
		}
		label := suffix(p.Serial)
		if labels[label] > 1 {
			label = p.Serial
		}
		physical := identity(p.Serial, p.WWN)
		d := Disk{
			ID: identity(physical, b.PartUUID), Physical: physical, Label: label,
			Number: numbers[p.Device], Partition: b.Partition, Size: b.Size * 512,
			State: "unknown", Format: b.Format, Reason: "unsupported",
			Device: b.Device, Serial: p.Serial, WWN: p.WWN, UUID: b.UUID,
			PartUUID: b.PartUUID, MajorMinor: b.Number, Parent: b.Parent,
			Start: b.Start, DiskSeq: p.Seq, ParentSize: p.Size * 512,
			Logical: p.Logical, BlockSize: p.Physical, Observed: now,
			binding: identity(boot, p, b),
		}
		system := b.System || slices.ContainsFunc(children[b.Device], func(c look.BlockFacts) bool { return c.System })
		reg := slices.IndexFunc(registered, func(r unlock.Identity) bool { return r.UUID == b.UUID || r.Serial == p.Serial && b.Parent == "" })
		switch {
		case system || b.Format == "swap":
			d.State, d.Reason = "excluded", "system"
		case len(children[b.Device]) != 0 || b.Parent == "" && b.Table != "":
			d.State, d.Reason = "excluded", "partitioned"
		case !kernelName.MatchString(b.Device) || !diskNumber.MatchString(b.Number) || p.Serial == "" || len(p.Serial) > 128 || p.Incomplete || b.Incomplete || p.Seq == 0 || p.Size == 0 || p.Size > ^uint64(0)/512 || b.Size == 0 || p.Logical == 0 || p.Physical == 0:
			d.State, d.Reason = "excluded", "identity"
		case serial[p.Serial] != 1 || p.WWN != "" && wwn[p.WWN] != 1 || b.PartUUID != "" && partID[b.PartUUID] != 1 || b.UUID != "" && uuid[b.UUID] != 1 && b.Format != memberFormat || b.SubUUID != "" && subID[b.SubUUID] != 1:
			d.State, d.Reason = "excluded", "duplicate"
		case b.Parent != "" && (!look.DataPartition(p, b, children[b.Parent]) || !diskUUID.MatchString(b.PartUUID)):
			d.State, d.Reason = "excluded", "boundary"
		case b.ReadOnly || p.ReadOnly:
			d.State, d.Reason = "excluded", "read_only"
		case reg >= 0:
			r := registered[reg]
			if r.UUID == b.UUID && r.Serial == p.Serial && b.Format == "crypto_LUKS" && (r.PartUUID == "" && r.Start == 0 && r.Sectors == 0 || r.PartUUID == b.PartUUID && r.Start == b.Start && r.Sectors == b.Size) {
				d.State, d.Reason, d.Number = "managed", "", r.Number
			} else {
				d.State, d.Reason = "excluded", "registration"
			}
		case len(b.Mounts) > 0 || len(b.Holders) > 0:
			d.State, d.Reason = "busy", "in_use"
		case b.Format == "" && b.UUID == "" && b.SubUUID == "":
			d.Reason = "inspect"
			if validCandidate(root, d) {
				d.State, d.Reason = "blank", "candidate"
			}
		case !diskUUID.MatchString(b.UUID):
			d.Reason = "signature"
		case b.Format == "ext4" || b.Format == "xfs" || b.Format == "btrfs":
			d.State, d.Reason = "kept", ""
		case b.Format == "crypto_LUKS":
			d.State, d.Reason = "encrypted", ""
		case b.Format == memberFormat && diskUUID.MatchString(b.SubUUID):
			d.State, d.Reason = "kept", ""
		}
		if d.State == "excluded" {
			d.ID = identity(d.ID, d.Device)
		}
		inv.Disks = append(inv.Disks, d)
	}
	for i := range inv.Disks {
		d := &inv.Disks[i]
		if d.Format == memberFormat && d.State == "kept" {
			for _, other := range inv.Disks {
				if other.Format == memberFormat && other.UUID == d.UUID && other.State == "kept" {
					d.Members = append(d.Members, other.ID)
				}
			}
			if len(d.Members) < 2 || len(d.Members) != uuid[d.UUID] {
				d.State, d.Reason = "unknown", "incomplete"
			}
		}
	}
	inv.Revision = identity(boot, blocks, registration, inv.Disks)
	return inv, nil
}

func suffix(serial string) string {
	r := []rune(serial)
	return string(r[max(0, len(r)-4):])
}

func validCandidate(root string, d Disk) bool {
	path := filepath.Join(root, candidatePath, "blank-"+d.ID)
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm() != 0600 || info.Size() != 64 || root == "/" && info.Sys().(*syscall.Stat_t).Uid != 0 {
		return false
	}
	proof, err := os.ReadFile(path)
	return err == nil && string(proof) == d.binding
}

func Prepare(inv Inventory, in Intent) (Plan, error) {
	if in.Revision == "" || in.Revision != inv.Revision {
		return Plan{}, errBinding
	}
	if len(in.IDs) == 0 || len(in.IDs) > 64 || len(in.Units) != 0 || len(in.Folders) > 128 || len(in.Folders) != 0 && in.Action != "keep" {
		return Plan{}, errSelection
	}
	allowed := map[string][]string{
		"preview": {"kept", "encrypted", "unknown"}, "keep": {"kept", "encrypted"}, "create": {"blank", "kept"},
		"add": {"blank"}, "replace": {"blank"}, "migrate": {"blank"}, "convert": {"managed"}, "rebuild": {"managed"},
		"passphrase": {"managed"}, "recovery": {"managed"}, "check": {"managed", "kept"}, "restore": {"encrypted"},
	}
	if !slices.Contains([]string{"create", "convert", "migrate", "add", "rebuild"}, in.Action) && in.Copies != 0 {
		return Plan{}, errSelection
	}
	if in.Copies < 0 || in.Copies > 3 || in.Action == "create" && in.Copies > len(in.IDs) {
		return Plan{}, errSelection
	}
	if in.Action == "replace" && len(in.IDs) != 1 {
		return Plan{}, errSelection
	}
	if in.Action == "replace" || in.Action == "migrate" || in.Action == "rebuild" && in.Source != "" {
		missing := missingMember.MatchString(in.Source) && in.Action != "migrate"
		if !missing && !slices.ContainsFunc(inv.Disks, func(d Disk) bool {
			return d.ID == in.Source && (d.State == "managed" || in.Action == "migrate" && d.State == "kept")
		}) {
			return Plan{}, errSelection
		}
	} else if in.Source != "" {
		return Plan{}, errSelection
	}
	for i, id := range in.Folders {
		if !opaqueID.MatchString(id) || slices.Contains(in.Folders[:i], id) {
			return Plan{}, errSelection
		}
	}
	in.IDs = slices.Clone(in.IDs)
	in.Folders = slices.Clone(in.Folders)
	p := Plan{ID: rand.Text(), Intent: in, Expires: time.Now().Add(15 * time.Minute)}
	seen := map[string]bool{}
	for _, id := range in.IDs {
		i := slices.IndexFunc(inv.Disks, func(d Disk) bool { return d.ID == id })
		if i < 0 || id == "" {
			return Plan{}, errSelection
		}
		d := inv.Disks[i]
		physical := d.Physical
		if physical == "" {
			physical = d.ID
		}
		if seen[physical] || !slices.Contains(allowed[in.Action], d.State) || d.State == "unknown" && d.Reason != "inspect" || d.Format == memberFormat && in.Action == "create" {
			return Plan{}, errSelection
		}
		seen[physical] = true
		p.Disks = append(p.Disks, d)
	}
	if in.Action == "migrate" {
		if _, err := migrationSource(inv, p); err != nil {
			return Plan{}, err
		}
	}
	if in.Action == "preview" || in.Action == "keep" {
		for _, d := range p.Disks {
			if d.Format == memberFormat {
				if len(d.Members) < 2 || len(d.Members) != len(p.Disks) || !slices.Contains(d.Members, p.Disks[0].ID) {
					return Plan{}, errSelection
				}
			} else if len(p.Disks) != 1 && !(in.Action == "preview" && d.State == "encrypted") {
				return Plan{}, errSelection
			}
		}
	}
	return p, nil
}
