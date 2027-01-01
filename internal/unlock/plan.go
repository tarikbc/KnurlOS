// Package unlock operates only on a root-registered set of existing LUKS2 disks.
package unlock

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"

	"github.com/tarikbc/KnurlOS/internal/look"
)

const MountPoint = "/srv/knurl"
const Target = "knurlos-data.target"

type Config struct {
	SyncWrites bool       `json:"syncWrites,omitempty"`
	Filesystem string     `json:"filesystem"`
	Members    []Identity `json:"members"`
	Units      []string   `json:"units"`
	Recovery   string     `json:"recovery,omitempty"`
}
type Identity struct {
	Number   int    `json:"number"`
	UUID     string `json:"uuid"`
	Serial   string `json:"serial"`
	PartUUID string `json:"partUUID,omitempty"`
	Start    uint64 `json:"start,omitempty"`
	Sectors  uint64 `json:"sectors,omitempty"`
}

type Member struct {
	Number int         `json:"number"`
	Label  string      `json:"label"`
	State  string      `json:"state"`
	Volume look.Volume `json:"-"`
}

func (m Member) mapper() string { return fmt.Sprintf("knurl-%d", m.Number) }

type Plan struct {
	Waiting   []string  `json:"waiting,omitempty"`
	Failed    []string  `json:"failed,omitempty"`
	Operation *Progress `json:"operation,omitempty"`
	Revision  string    `json:"revision,omitempty"`
	Boot      look.Boot `json:"boot"`
	State     string    `json:"state"`
	Members   []Member  `json:"members,omitempty"`
	Missing   int       `json:"missing,omitempty"`
	Degraded  bool      `json:"degraded,omitempty"`
	Units     []string  `json:"units,omitempty"`
	Recovery  string    `json:"recovery,omitempty"`
	Mounted   bool      `json:"mounted,omitempty"`
	ReadOnly  bool      `json:"readOnly,omitempty"`
	Config    Config    `json:"-"`
	proof     string
	mirror    bool
	triple    bool
}

var uuid = regexp.MustCompile("^[a-f0-9]{8}-[a-f0-9]{4}-[a-f0-9]{4}-[a-f0-9]{4}-[a-f0-9]{12}$")
var service = regexp.MustCompile("^[A-Za-z0-9][A-Za-z0-9_.@-]{0,120}[.]service$")
var device = regexp.MustCompile("^[a-zA-Z0-9_-]+$")
var ErrConfig = errors.New("cannot verify the registered disks")

func protected(info os.FileInfo, root string) bool {
	st, ok := info.Sys().(*syscall.Stat_t)
	return ok && (st.Uid == 0 || root != "/" && int(st.Uid) == os.Geteuid()) && info.Mode().Perm()&0022 == 0
}

// Registration reads the root-owned disk configuration without touching
// devices. Inventory and unlock must accept precisely the same file.
func Registration(root string) (Config, error) { return readConfig(root) }

func readConfig(root string) (Config, error) {
	var cfg Config
	for _, dir := range []string{"etc", "etc/knurlos"} {
		st, err := os.Lstat(filepath.Join(root, dir))
		if err != nil {
			return cfg, err
		}
		if !st.IsDir() || !protected(st, root) {
			return cfg, ErrConfig
		}
	}
	f, err := os.OpenFile(filepath.Join(root, "etc/knurlos/disks.json"), os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return cfg, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() || !protected(st, root) || st.Size() > 32768 {
		return cfg, ErrConfig
	}
	d := json.NewDecoder(io.LimitReader(f, 32769))
	d.DisallowUnknownFields()
	if d.Decode(&cfg) != nil || d.Decode(new(any)) != io.EOF || !uuid.MatchString(cfg.Filesystem) || len(cfg.Members) == 0 || len(cfg.Members) > 64 || len(cfg.Units) > 64 {
		return cfg, ErrConfig
	}
	if cfg.Recovery != "" && cfg.Recovery != "text" && cfg.Recovery != "groups" {
		return cfg, ErrConfig
	}
	for _, u := range cfg.Units {
		if !service.MatchString(u) || strings.HasPrefix(u, "knurlos-") {
			return cfg, ErrConfig
		}
	}
	seen := map[string]bool{}
	for _, m := range cfg.Members {
		if m.Number < 1 || m.Number > 999 || !uuid.MatchString(m.UUID) || strings.TrimSpace(m.Serial) != m.Serial || m.Serial == "" || len(m.Serial) > 128 {
			return cfg, ErrConfig
		}
		if m.PartUUID != "" || m.Start != 0 || m.Sectors != 0 {
			if !uuid.MatchString(m.PartUUID) || m.Start == 0 || m.Sectors == 0 || m.Start > ^uint64(0)-m.Sectors || seen["part:"+m.PartUUID] {
				return cfg, ErrConfig
			}
			seen["part:"+m.PartUUID] = true
		}
		for _, k := range []string{fmt.Sprint(m.Number), "uuid:" + m.UUID, "serial:" + m.Serial} {
			if seen[k] {
				return cfg, ErrConfig
			}
			seen[k] = true
		}
	}
	slices.SortFunc(cfg.Members, func(a, b Identity) int { return a.Number - b.Number })
	return cfg, nil
}

func digest(v any) string { b, _ := json.Marshal(v); return fmt.Sprintf("%x", sha256.Sum256(b)) }

func Discover(ctx context.Context, root string) (Plan, error) {
	cfg, err := readConfig(root)
	if errors.Is(err, os.ErrNotExist) {
		return Plan{State: "off"}, nil
	}
	if err != nil {
		return Plan{}, ErrConfig
	}
	volumes, stores, err := look.Volumes(ctx, root)
	if err != nil {
		return Plan{}, ErrConfig
	}
	boot := look.BootState(ctx, root)
	if !uuid.MatchString(boot.ID) {
		return Plan{}, ErrConfig
	}
	return inspect(root, cfg, boot, volumes, stores)
}

func inspect(root string, cfg Config, boot look.Boot, volumes []look.Volume, stores []look.Storage) (Plan, error) {
	p := Plan{Config: cfg, State: "closed", Boot: boot, Units: cfg.Units, Recovery: cfg.Recovery, proof: digest(cfg)}
	var selected []look.Volume
	open := 0
	for _, want := range cfg.Members {
		label := []rune(want.Serial)
		m := Member{Number: want.Number, Label: string(label[max(0, len(label)-4):]), State: "missing"}
		// A missing member and the proposed replacement can share their
		// last four characters. Expand the label on both sides of the review.
		ambiguous := func(serial string) bool { return serial != want.Serial && strings.HasSuffix(serial, m.Label) }
		if slices.ContainsFunc(volumes, func(v look.Volume) bool { return ambiguous(v.Serial) }) ||
			slices.ContainsFunc(cfg.Members, func(d Identity) bool { return ambiguous(d.Serial) }) {
			m.Label = want.Serial
		}
		present := false
		for _, v := range volumes {
			if v.Mapper == m.mapper() && v.UUID != want.UUID {
				return Plan{}, ErrConfig
			}
			if v.UUID != want.UUID {
				if v.Serial == want.Serial {
					present = true
				}
				continue
			}
			if want.PartUUID != "" {
				if !look.RegisteredPartition(root, v, want.PartUUID, want.Start, want.Sectors) {
					return Plan{}, ErrConfig
				}
			} else if v.System {
				return Plan{}, ErrConfig
			}
			if m.State != "missing" || v.Serial != want.Serial || v.Busy || !device.MatchString(v.Device) || v.Number == "" {
				return Plan{}, ErrConfig
			}
			m.Volume = v
			m.State = "closed"
			if v.Mapper != "" {
				if v.Mapper != m.mapper() || v.Kind != "btrfs" || v.Filesystem != cfg.Filesystem {
					return Plan{}, ErrConfig
				}
				m.State = "open"
				open++
			}
		}
		if m.State == "missing" {
			if present {
				return Plan{}, ErrConfig
			}
			p.Missing++
		}
		selected = append(selected, m.Volume)
		p.Members = append(p.Members, m)
	}
	for _, v := range volumes {
		if v.Filesystem == cfg.Filesystem && !slices.Contains(selected, v) {
			return Plan{}, ErrConfig
		}
	}
	for _, s := range stores {
		if s.Path != MountPoint && s.ID != cfg.Filesystem {
			continue
		}
		if s.Path != MountPoint || s.ID != cfg.Filesystem || s.Kind != "btrfs" || s.System || s.Problem != "" || open == 0 || s.Have != open {
			return Plan{}, ErrConfig
		}
		if !s.Counted || s.Lost || s.Want != len(cfg.Members) || !s.ReadOnly && (s.Have != s.Want || p.Missing != 0) || !membership(root, s, selected) {
			return Plan{}, ErrConfig
		}
		p.Mounted = true
		p.ReadOnly = s.ReadOnly
		p.mirror = slices.ContainsFunc(s.Layers, func(layer string) bool { return layer == "Btrfs raid1" || layer == "Btrfs raid1c3" }) && s.Spare >= 1 && s.Counted && s.Want == len(cfg.Members) && s.Have == s.Want && s.Work == "" && !s.Lost
		p.triple = p.mirror && s.Spare >= 2 && len(cfg.Members) >= 3 && slices.Contains(s.Layers, "Btrfs raid1c3") && threeProfiles(root, cfg.Filesystem)

	}
	switch {
	case p.Mounted && p.Missing == 0 && open == len(p.Members) && !p.ReadOnly:
		p.State = "open"
	case p.Mounted || open > 0 && open < len(p.Members):
		p.State = "partial"
	case p.Missing > 0:
		p.State = "missing"
	case open == len(p.Members):
		p.State = "mount"
	}
	if p.Missing >= 1 && p.Missing <= 2 && len(p.Members) > p.Missing && open == 0 {
		proof, _ := os.ReadFile(filepath.Join(root, "var/lib/knurlos-open/mirror"))
		p.Degraded = p.Missing == 1 && string(proof) == p.proof || string(proof) == p.proof+":2"
	}
	p.Revision = digest([]any{cfg, boot.ID, selected, p.Mounted, p.ReadOnly, p.Degraded})
	return p, nil
}

// Match both physical disks and the kernel's active mapper device numbers.
// Missing or unreadable sysfs data is never evidence of a complete volume.
func membership(root string, s look.Storage, volumes []look.Volume) bool {
	if len(s.Disks) != s.Have {
		return false
	}
	dir := filepath.Join(root, "sys/fs/btrfs", s.ID, "devices")
	devices, err := os.ReadDir(dir)
	if err != nil || len(devices) != s.Have {
		return false
	}
	numbers := map[string]bool{}
	for _, d := range devices {
		b, err := os.ReadFile(filepath.Join(dir, d.Name(), "dev"))
		if err != nil {
			return false
		}
		n := strings.TrimSpace(string(b))
		if n == "" || numbers[n] {
			return false
		}
		numbers[n] = true
	}
	for _, v := range volumes {
		if v.Device == "" {
			continue
		}
		if v.Mapper == "" || !numbers[v.MappedNumber] || !slices.Contains(s.Disks, v.DiskID) {
			return false
		}
		delete(numbers, v.MappedNumber)
	}
	return len(numbers) == 0
}

func (p *Plan) services(states map[string]string) {
	p.Waiting, p.Failed = nil, nil
	if p.State == "mount" || p.State == "open" && states[Target] != "active" {
		p.State = "resume"
	}
	for _, u := range p.Units {
		if states[u] == "failed" || p.State == "open" && states[u] == "inactive" {
			p.Failed = append(p.Failed, u)
		} else if states[u] != "active" {
			p.Waiting = append(p.Waiting, u)
		}
	}
}
