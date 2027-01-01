// Package storage prepares reviewed disk operations from cached identities.
package storage

import "time"

type Inventory struct {
	Revision string `json:"revision"`
	BootID   string `json:"bootID"`
	Disks    []Disk `json:"disks"`
}

type Disk struct {
	ID        string   `json:"id"`
	Physical  string   `json:"physical"`
	Label     string   `json:"label"`
	Number    int      `json:"number"`
	Partition int      `json:"partition,omitempty"`
	Size      uint64   `json:"size"`
	State     string   `json:"state"`
	Format    string   `json:"format"`
	Reason    string   `json:"reason,omitempty"`
	Members   []string `json:"members,omitempty"`

	Device, Serial, WWN, UUID, PartUUID, MajorMinor, Parent string    `json:"-"`
	Start, DiskSeq, ParentSize, Logical, BlockSize          uint64    `json:"-"`
	Observed                                                time.Time `json:"-"`
	binding                                                 string
}

type Intent struct {
	Action   string   `json:"action"`
	Revision string   `json:"revision"`
	IDs      []string `json:"ids"`
	Copies   int      `json:"copies,omitempty"`
	Folders  []string `json:"folders,omitempty"`
	Source   string   `json:"source,omitempty"`
	Units    []string `json:"units,omitempty"`
}

type Plan struct {
	OwnerName string    `json:"-"`
	ID        string    `json:"id"`
	Intent    Intent    `json:"intent"`
	Disks     []Disk    `json:"disks"`
	Expires   time.Time `json:"expires"`
	Actor     int64     `json:"-"`
}

type PreviewResult struct {
	VerifiedCopies int            `json:"verifiedCopies,omitempty"`
	Restore        *RestoreReview `json:"restore,omitempty"`
	Folders        []Folder       `json:"folders"`
	Format         string         `json:"format"`
	Features       []string       `json:"features"`
	Warnings       []string       `json:"warnings"`
}

type Folder struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

func migrationSource(inv Inventory, p Plan) (Disk, error) {
	for _, s := range inv.Disks {
		if s.ID != p.Intent.Source || s.State != "kept" || s.Format != "ext4" && s.Format != "xfs" && s.Format != "btrfs" {
			continue
		}
		for _, d := range p.Disks {
			if d.Physical == s.Physical || d.State != "blank" {
				return Disk{}, errSelection
			}
		}
		return s, nil
	}
	return Disk{}, errSelection
}

// RestoreReview contains no registry paths, service names or old credentials.
type RestoreReview struct {
	Owner   string    `json:"owner"`
	At      time.Time `json:"at"`
	Members int       `json:"members"`
}

const runtimePath = "/run/knurlos-storage"
