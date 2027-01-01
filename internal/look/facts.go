// Package look reads the state of the server: disks, health, memory, apps,
// machines and jobs. It only looks. It changes nothing, starts nothing and
// wakes no sleeping disk.
package look

import (
	"context"
	"errors"
	"slices"
	"time"
)

// Part is one group of facts with its own time. Problem is "" if the values
// are good. An old value never takes the place of a missing one.
type Part[T any] struct {
	At      time.Time `json:"at"`
	Problem string    `json:"problem"`
	Values  T         `json:"values"`
}

// What a Problem can be.
const (
	Absent     = "absent"  // not installed on this server
	Off        = "off"     // installed, but it does not run
	Reading    = "reading" // the first look is not ready
	Timeout    = "timeout"
	Unreadable = "unreadable"
)

// Facts is all that the panel knows about the server.
type Facts struct {
	Now      time.Time               `json:"now,omitzero"` // when the answer was made
	Host     string                  `json:"host"`
	Storages Part[[]Storage]         `json:"storages"`
	Disks    Part[[]Disk]            `json:"disks"`
	Health   Part[map[string]Health] `json:"health"` // by the ID of the disk
	Memory   Part[Memory]            `json:"memory"`
	Apps     Part[[]App]             `json:"apps"`
	Machines Part[[]Machine]         `json:"machines"`
	Jobs     Part[[]Job]             `json:"jobs"`
	Services Part[[]string]          `json:"services"` // failed services that are not a job
}

// Storage is one file system on one or more disks.
type Storage struct {
	ID       string            `json:"id"`     // the UUID
	Name     string            `json:"name"`   // the label or the last folder. "" for the system without a label
	Path     string            `json:"path"`   // the shortest one
	Kind     string            `json:"kind"`   // "btrfs", "ext4" or "xfs"
	Layers   []string          `json:"layers"` // from the disk up: "LUKS", "Btrfs raid1"
	Used     uint64            `json:"used"`
	Free     uint64            `json:"free"`     // what a normal user can write
	Spare    int               `json:"spare"`    // how many disks can stop now without a loss. -1: not known
	Want     int               `json:"want"`     // disks that should be there
	Have     int               `json:"have"`     // disks that are there and complete
	Counted  bool              `json:"counted"`  // the storage itself knows Want. If not, a disk that is gone is missing in it too
	Lost     bool              `json:"lost"`     // more disks are missing than can: some files are on none of the others
	ReadOnly bool              `json:"readOnly"` // and /etc/fstab does not ask for it
	Fixed    bool              `json:"fixed"`    // /etc/fstab names it, so it should be here
	System   bool              `json:"system"`
	Work     string            `json:"work"`           // "", "copy" or "check"
	Done     float64           `json:"done"`           // 0 to 1
	Care     string            `json:"care,omitempty"` // scrub evidence for this filesystem and its current counters
	Faults   map[string]uint64 `json:"faults"`         // counted by Btrfs, by the ID of the disk. "": more than one disk
	Disks    []string          `json:"disks"`
	Problem  string            `json:"problem"` // "unreadable": nobody knows how much is used
}

// Full is how full the storage is, 0 to 1. The size of the disks does not say
// it: Btrfs and ext4 keep a part that nobody can write.
func (s Storage) Full() float64 {
	if s.Used+s.Free == 0 {
		return 0
	}
	return float64(s.Used) / float64(s.Used+s.Free)
}

// Disk is one real disk. Its name ("Disk 1") comes from the panel, which knows
// the disks that were here before.
type Disk struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Model   string `json:"model"`
	Serial  string `json:"serial"`
	Size    uint64 `json:"size"`
	Kind    string `json:"kind"`    // "hdd", "ssd", "nvme", "card" (built in) or "sd"
	Outside bool   `json:"outside"` // on USB or in a card reader
	Locked  bool   `json:"locked"`  // has LUKS that is closed
	Early   bool   `json:"early"`   // it came a moment ago, so its ID can change

	Device string `json:"-"` // "sda". It can change at each start, so it is never shown and never kept
}

// Health is what the disk says about itself. 0 for a temperature: not known. A
// disk without such values, for example a built-in card, has no Health at all.
type Health struct {
	Problem   string `json:"problem"` // "timeout" or "unreadable": it should have values
	Asleep    bool   `json:"asleep"`  // then the other values are empty
	Failing   bool   `json:"failing"`
	Temp      int    `json:"temp"`
	TempLimit int    `json:"tempLimit"`
	Bad       uint64 `json:"bad"` // parts that do not work any more
	Hours     uint64 `json:"hours"`

	Read time.Time `json:"read,omitzero"` // when it said this, if it says nothing now
}

// Memory is in bytes. Used is what cannot be given to another program.
type Memory struct {
	Total uint64 `json:"total"`
	Used  uint64 `json:"used"`
	Free  uint64 `json:"free"`
}

// App is a Compose project, or one container without a project.
type App struct {
	ID         string    `json:"id"`
	Name       string    `json:"name"`
	Image      string    `json:"image"`
	State      string    `json:"state"` // "on", "off", "starting", "failing", "stopped" (with a fault) or "sick"
	Since      time.Time `json:"since"`
	Tries      int       `json:"tries"`
	Memory     uint64    `json:"memory"`
	Ports      []int     `json:"ports"` // open to the network, TCP
	Containers []string  `json:"containers"`

	Speaker string `json:"-"` // the container whose lines say most about the state
}

// Machine is a virtual machine of libvirt.
type Machine struct {
	Name   string `json:"name"`
	On     bool   `json:"on"`
	Memory uint64 `json:"memory"`
}

// Job is something that runs at fixed times.
type Job struct {
	ID     string    `json:"id"`
	Unit   string    `json:"unit"` // its timer, "" without one
	Name   string    `json:"name"`
	Start  time.Time `json:"start,omitzero"`
	End    time.Time `json:"end,omitzero"`
	Next   time.Time `json:"next,omitzero"`
	Result string    `json:"result"` // "ok", "failed", "running", "never", "unknown" or "unreadable" (a broken file)
	Timer  string    `json:"timer"`  // "on", "off" (the owner turned it off), "stopped" (on, but it does not wait) or ""
	Every  int64     `json:"every"`  // milliseconds from one run to the next, 0 if nobody says it
	Files  uint64    `json:"files"`
	Bytes  uint64    `json:"bytes"`

	Skipped time.Time `json:"skipped,omitzero"` // its timer started it then, and it did not run
}

// HideOurs takes away a fault that is not one of the owner: we brought smartd,
// and it ends with a fault if no disk has health values. The list can belong to
// another one, so this makes a new one.
func (f *Facts) HideOurs() {
	if len(f.Health.Values) == 0 {
		f.Services.Values = slices.DeleteFunc(slices.Clone(f.Services.Values), func(s string) bool { return s == "smartmontools" || s == "smartd" })
	}
}

// newPart gives the values, or why there are none.
func newPart[T any](at time.Time, values T, err error) Part[T] {
	switch {
	case err == nil:
		return Part[T]{At: at, Values: values}
	case errors.Is(err, context.DeadlineExceeded):
		return Part[T]{At: at, Problem: Timeout}
	default:
		return Part[T]{At: at, Problem: Unreadable}
	}
}

// Volume holds kernel identities for the root helper. Never send it to a page.
type Volume struct {
	DiskID, MappedNumber         string
	UUID, Serial, Device, Number string
	Mapper, Filesystem, Kind     string
	System, Busy                 bool
}
