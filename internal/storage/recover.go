package storage

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"strings"
	"syscall"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/tarikbc/KnurlOS/internal/unlock"
)

// This is a closed allowlist. Never serialize the panel's account or database
// records or copy a list of service units into a new installation.
type portableSettings struct {
	SyncWrites bool              `json:"syncWrites,omitempty"`
	Version    int               `json:"version"`
	Owner      string            `json:"owner"`
	At         time.Time         `json:"at"`
	Filesystem string            `json:"filesystem"`
	Members    []unlock.Identity `json:"members"`
	Recovery   string            `json:"recovery"`
}

var errSettings = errors.New("invalid_settings")

func (s portableSettings) review() RestoreReview {
	return RestoreReview{Owner: s.Owner, At: s.At, Members: len(s.Members)}
}

func validDisplayName(name string) bool {
	return name != "" && utf8.ValidString(name) && utf8.RuneCountInString(name) <= 60 &&
		strings.TrimSpace(name) == name && !strings.ContainsAny(name, "/\\") &&
		strings.IndexFunc(name, func(r rune) bool { return unicode.IsControl(r) || unicode.In(r, unicode.Cf) }) < 0
}

func decodeSettings(data []byte, filesystem string, disks []Disk) (portableSettings, error) {
	var s portableSettings
	if len(data) > 32768 || json.Unmarshal(data, &s) != nil {
		return portableSettings{}, errSettings
	}
	// Only accept snapshots produced by this writer. This also rejects duplicate
	// fields, alternate spellings, unknown schema fields and injected paths.
	canonical, err := json.Marshal(s)
	if err != nil || !bytes.Equal(bytes.TrimSpace(data), canonical) || s.Version != 1 || !validDisplayName(s.Owner) || s.At.IsZero() || s.At.After(time.Now().Add(5*time.Minute)) ||
		s.Filesystem != filesystem || !diskUUID.MatchString(filesystem) || len(disks) == 0 || len(disks) > 64 || len(s.Members) != len(disks) || s.Recovery != "groups" {
		return portableSettings{}, errSettings
	}
	seen := map[string]bool{}
	last := 0
	for _, m := range s.Members {
		if !diskUUID.MatchString(m.UUID) || m.Number <= last || m.Number > 999 || m.Serial == "" || len(m.Serial) > 128 || seen["s"+m.Serial] || seen["u"+m.UUID] {
			return portableSettings{}, errSettings
		}
		seen["s"+m.Serial], seen["u"+m.UUID] = true, true
		last = m.Number
		found := false
		for _, d := range disks {
			if d.UUID != m.UUID || d.Serial != m.Serial || d.Format != "crypto_LUKS" || d.State != "encrypted" && d.State != "managed" {
				continue
			}
			if d.Partition == 0 {
				found = m.PartUUID == "" && m.Start == 0 && m.Sectors == 0
			} else {
				found = m.PartUUID == d.PartUUID && diskUUID.MatchString(m.PartUUID) && m.Start == d.Start && m.Sectors == d.Size/512
			}
			if d.State == "managed" && d.Number != m.Number {
				found = false
			}
		}
		if !found {
			return portableSettings{}, errBinding
		}
	}
	return s, nil
}

// The detached root process reads the recovery key only at final restore,
// never in a preview. Refuse symlinks, shared files and unsafe permissions.
func recoveryBytes(system *os.Root) ([]byte, error) {
	dir, err := system.Lstat("private")
	if err != nil || !dir.IsDir() || dir.Mode().Perm() != 0700 || dir.Sys().(*syscall.Stat_t).Uid != uint32(os.Geteuid()) {
		return nil, errSettings
	}
	private, err := system.OpenRoot("private")
	if err != nil {
		return nil, errSettings
	}
	defer private.Close()
	st, err := private.Lstat("recovery")
	if err != nil || !st.Mode().IsRegular() || st.Mode().Perm() != 0600 || st.Size() != 48 || st.Sys().(*syscall.Stat_t).Uid != uint32(os.Geteuid()) || st.Sys().(*syscall.Stat_t).Nlink != 1 {
		return nil, errSettings
	}
	f, err := private.OpenFile("recovery", os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, errSettings
	}
	defer f.Close()
	check, err := f.Stat()
	if err != nil || !os.SameFile(st, check) {
		return nil, errSettings
	}
	key := make([]byte, 48)
	if _, err := io.ReadFull(f, key); err != nil || !validPaper(key) {
		clear(key)
		return nil, errSettings
	}
	return key, nil
}
