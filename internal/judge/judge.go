// Package judge says what is wrong with the server, from the facts of look. It
// has no clock, reads no file and asks nobody, so each rule has a test.
package judge

import (
	"cmp"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/tarikbc/KnurlOS/internal/look"
)

// Finding is one thing that the owner should know. Its words are in
// words/en.json: Key + ".title", ".text" and ".do". The value "form" names
// another text, for example ".safe".
type Finding struct {
	Key    string            `json:"key"`
	Light  string            `json:"light"` // "bad", "warn", or "" while the first look runs
	About  string            `json:"about"` // "disk:<id>", "storage:<id>", "app:<id>", "job:<id>" or ""
	In     string            `json:"in"`    // the storage that it belongs to, or ""
	Values map[string]string `json:"values"`
}

// Known is a storage or a disk that was here before.
type Known struct {
	Kind   string // "storage" or "disk"
	ID     string
	Name   string
	Number int // of a disk: "Disk 2" keeps its number when Disk 1 is gone
	System bool
	Serial string
	Size   uint64
	In     string // the storage of this disk
	Spare  int    // of this storage, when the disk was here
	Last   time.Time
}

// Keys has all findings, the most important first. In a list, red comes before
// amber.
var Keys = []string{
	"looking", "unseen",
	"disk.gone", "raid.missing", "storage.gone", "storage.locked", "storage.readonly", "disk.failing", "storage.full",
	"raid.copying", "storage.faults", "disk.old", "disk.hot", "memory.full",
	"apps.off", "app.failing", "app.stopped", "app.sick",
	"job.failed", "job.late", "job.stopped", "service.failed",
}

const (
	bad  = "bad"
	warn = "warn"

	fresh      = 30 * time.Second // older facts say nothing about now
	clockMoves = 5 * time.Second  // a small step back of the clock is normal

	fullWarn, fullBad = .85, .95
	memoryPart        = 20 // the memory is full with less than 1/20 free
)

// FreshHealth is how old the health of the disks may be.
const FreshHealth = 90 * time.Second

// Judge gives all findings, the worst first. An empty list says that all is well
// and that the panel could see it.
func Judge(f look.Facts, known []Known, now time.Time) []Finding {
	c := &court{Facts: f, known: known, now: now, all: []Finding{}, names: map[string]string{}}
	for _, d := range f.Disks.Values {
		c.names[d.ID] = d.Name
	}
	c.groups()
	c.gone()
	c.storages()
	c.health()
	c.memory()
	c.apps()
	c.jobs()
	if len(c.unseen) > 0 {
		c.add("unseen", warn, "", "", "what", strings.Join(c.unseen, ","))
	}
	if len(c.all) == 0 && len(c.reading) > 0 {
		c.add("looking", "", "", "", "what", strings.Join(c.reading, ","))
	}
	slices.SortStableFunc(c.all, func(a, b Finding) int {
		return cmp.Or(cmp.Compare(rank(a), rank(b)), cmp.Compare(slices.Index(Keys, a.Key), slices.Index(Keys, b.Key)))
	})
	return c.all
}

func rank(f Finding) int {
	if f.Light == bad {
		return 0
	}
	return 1
}

type court struct {
	look.Facts
	known []Known
	now   time.Time

	names           map[string]string // of the disks that are here
	missing         map[string]int    // disks that are gone, by their storage
	unseen, reading []string
	all             []Finding

	seesDisks, seesHealth, seesMemory, seesApps, seesMachines, seesJobs, seesServices bool
}

func (c *court) add(key, light, about, in string, pairs ...string) {
	values := map[string]string{}
	for i := 0; i < len(pairs); i += 2 {
		if pairs[i+1] != "" {
			values[pairs[i]] = pairs[i+1]
		}
	}
	c.all = append(c.all, Finding{key, light, about, in, values})
}

/* ---------- What we can see ---------- */

func current(problem string, at, now time.Time, limit time.Duration) bool {
	age := now.Sub(at)
	return (problem == "" || problem == look.Absent || problem == look.Off) && age <= limit && age >= -clockMoves
}

func (c *court) groups() {
	see := func(what, problem string, at time.Time, limit time.Duration) bool {
		list := &c.unseen
		if problem == look.Reading {
			list = &c.reading
		} else if current(problem, at, c.now, limit) {
			return true
		}
		if !slices.Contains(*list, what) {
			*list = append(*list, what)
		}
		return false
	}
	disks := see("disks", c.Disks.Problem, c.Disks.At, fresh)
	storages := see("disks", c.Storages.Problem, c.Storages.At, fresh)
	c.seesDisks = disks && storages
	c.seesHealth = see("healths", c.Health.Problem, c.Health.At, FreshHealth)
	c.seesMemory = see("memory", c.Memory.Problem, c.Memory.At, fresh)
	c.seesApps = see("apps", c.Apps.Problem, c.Apps.At, fresh)
	c.seesMachines = see("machines", c.Machines.Problem, c.Machines.At, fresh)
	c.seesJobs = see("jobs", c.Jobs.Problem, c.Jobs.At, fresh)
	c.seesServices = see("services", c.Services.Problem, c.Services.At, fresh)
}

// blind adds one thing that has no values. The names are in one list with
// commas, so a name has none.
func (c *court) blind(kind, name string) {
	c.unseen = append(c.unseen, kind+":"+strings.ReplaceAll(name, ",", " "))
}

/* ---------- Disks ---------- */

// gone looks for the disks and the storages that were here before.
func (c *court) gone() {
	c.missing = map[string]int{}
	if !c.seesDisks {
		return
	}
	here := map[string]look.Disk{}
	for _, d := range c.Disks.Values {
		here[d.ID] = d
	}
	spare, unsure := map[string]int{}, map[string]bool{}
	for _, k := range c.known {
		if _, ok := here[k.ID]; k.Kind == "disk" && !ok {
			c.missing[k.In]++
			spare[k.In] = max(spare[k.In], k.Spare)
			unsure[k.In] = unsure[k.In] || k.Spare < 0
		}
	}
	locked := false
	for _, k := range c.known {
		if k.Kind != "disk" {
			continue
		}
		if d, ok := here[k.ID]; ok {
			locked = locked || d.Locked
			continue
		}
		form := ""
		if k.In != "" && !unsure[k.In] && c.missing[k.In] <= spare[k.In] {
			form = "safe"
		}
		c.add("disk.gone", bad, "disk:"+k.ID, k.In, "disk", k.Name, "serial", k.Serial, "size", number(k.Size), "date", moment(k.Last), "form", form)
	}
	for _, d := range c.Disks.Values {
		locked = locked || d.Locked && !d.Outside
	}
	if locked {
		c.add("storage.locked", warn, "", "")
	}
	for _, k := range c.known {
		if k.Kind != "storage" || c.storage(k.ID) != nil || c.missing[k.ID] > 0 {
			continue
		}
		disks, closed := 0, false
		for _, d := range c.known {
			if d.Kind == "disk" && d.In == k.ID {
				disks++
				closed = closed || here[d.ID].Locked
			}
		}
		// Without a disk it is an old file system: another one took its place.
		if disks > 0 && !closed {
			c.add("storage.gone", bad, "storage:"+k.ID, k.ID, "storage", k.Name, "date", moment(k.Last))
		}
	}
}

func (c *court) storage(id string) *look.Storage {
	if i := slices.IndexFunc(c.Storages.Values, func(s look.Storage) bool { return s.ID == id }); i >= 0 {
		return &c.Storages.Values[i]
	}
	return nil
}

// in gives the storage of a disk that is here.
func (c *court) in(disk string) string {
	for _, s := range c.Storages.Values {
		if slices.Contains(s.Disks, disk) {
			return s.ID
		}
	}
	return ""
}

func (c *court) storages() {
	for _, s := range c.Storages.Values {
		about := "storage:" + s.ID
		form := "" // one more disk can take files with it
		switch {
		case s.Spare < 0:
			form = "unknown"
		case s.Spare > 0:
			form = "more"
		}
		switch n := s.Want - s.Have; {
		case n <= 0:
		case s.Work == "copy":
			c.add("raid.copying", warn, about, s.ID, "storage", s.Name, "percent", strconv.FormatFloat(s.Done, 'g', 4, 64), "form", form)
		case c.missing[s.ID] == 0:
			c.add("raid.missing", bad, about, s.ID, "storage", s.Name, "n", strconv.Itoa(n), "form", form)
		}
		if !guest(s, c.Disks.Values) {
			if s.ReadOnly {
				c.add("storage.readonly", bad, about, s.ID, "storage", s.Name)
			}
			if full := s.Full(); full >= fullWarn {
				light := warn
				if full >= fullBad {
					light = bad
				}
				c.add("storage.full", light, about, s.ID, "storage", s.Name, "free", number(s.Free))
			}
		}
		for _, d := range slices.Sorted(maps.Keys(s.Faults)) {
			about, name := about, s.Name
			if c.names[d] != "" {
				about, name = "disk:"+d, c.names[d]
			}
			c.add("storage.faults", warn, about, s.ID, "disk", name, "n", number(s.Faults[d]))
		}
	}
}

func (c *court) health() {
	for _, d := range c.Disks.Values {
		h, about, in := c.Health.Values[d.ID], "disk:"+d.ID, c.in(d.ID)
		if h.Problem != "" && c.seesHealth {
			c.blind("health", d.Name)
		}
		switch {
		case h.Failing:
			c.add("disk.failing", bad, about, in, "disk", d.Name)
		case h.Bad > 0:
			c.add("disk.old", warn, about, in, "disk", d.Name, "n", number(h.Bad))
		}
		if h.Temp > 0 && h.TempLimit > 0 && h.Temp >= h.TempLimit {
			c.add("disk.hot", warn, about, in, "disk", d.Name, "temp", strconv.Itoa(h.Temp), "limit", strconv.Itoa(h.TempLimit))
		}
	}
}

/* ---------- Memory, apps, jobs ---------- */

func (c *court) memory() {
	m := c.Memory.Values
	if m.Total == 0 || m.Free*memoryPart >= m.Total {
		return
	}
	if !c.seesApps || !c.seesMachines { // who uses the most is then a guess
		c.add("memory.full", warn, "", "", "form", "free", "size", number(m.Free))
		return
	}
	name, most, sum := "", uint64(0), uint64(0)
	count := func(who string, size uint64) {
		sum += size
		if size > most {
			name, most = who, size
		}
	}
	for _, a := range c.Apps.Values {
		count(a.Name, a.Memory)
	}
	for _, v := range c.Machines.Values {
		count(v.Name, v.Memory)
	}
	if rest := m.Used - min(m.Used, sum); rest > most {
		c.add("memory.full", warn, "", "", "form", "rest", "size", number(rest))
		return
	}
	c.add("memory.full", warn, "", "", "name", name, "size", number(most))
}

func (c *court) apps() {
	if c.Apps.Problem == look.Off {
		c.add("apps.off", warn, "", "")
		return
	}
	for _, a := range c.Apps.Values {
		switch about := "app:" + a.ID; a.State {
		case "failing":
			c.add("app.failing", warn, about, "", "app", a.Name, "n", strconv.Itoa(a.Tries))
		case "stopped":
			c.add("app.stopped", warn, about, "", "app", a.Name, "time", moment(a.Since))
		case "sick":
			c.add("app.sick", warn, about, "", "app", a.Name)
		}
	}
}

func (c *court) jobs() {
	for _, j := range c.Jobs.Values {
		about, last, every := "job:"+j.ID, j.End, time.Duration(j.Every)*time.Millisecond
		if last.IsZero() {
			last = j.Start
		}
		switch {
		case j.Result == "unreadable":
			if c.seesJobs {
				c.blind("job", j.Name)
			}
			continue
		case j.Result == "failed" && j.Timer != "off": // the owner knows about a job that he turned off
			c.add("job.failed", warn, about, "", "job", j.Name, "time", moment(last))
		// systemd starts its own jobs. Only a script on another timer can forget one.
		case j.Timer == "" && every > 0 && !last.IsZero() && c.now.Sub(last) > every+every/2+time.Hour:
			c.add("job.late", warn, about, "", "job", j.Name, "every", strconv.FormatInt(j.Every, 10), "time", moment(last))
		}
		if j.Timer == "stopped" {
			c.add("job.stopped", warn, about, "", "job", j.Name)
		}
	}
	for _, s := range c.Services.Values {
		c.add("service.failed", warn, "", "", "service", s)
	}
}

/* ---------- What to know for the next time ---------- */

// guest says that a storage is on USB and /etc/fstab does not name it: it may go
// at any time.
func guest(s look.Storage, disks []look.Disk) bool {
	return !s.Fixed && slices.ContainsFunc(disks, func(d look.Disk) bool { return d.Outside && slices.Contains(s.Disks, d.ID) })
}

// Seen gives the disks and the storages that are here now and must not go without
// a word. known is what we had before.
func Seen(f look.Facts, known []Known) []Known {
	if f.Disks.Problem != "" || f.Storages.Problem != "" {
		return nil // what we cannot see teaches nothing
	}
	var seen []Known
	part := map[string]Known{} // of a disk: its storage
	for _, s := range f.Storages.Values {
		if guest(s, f.Disks.Values) {
			continue
		}
		seen = append(seen, Known{Kind: "storage", ID: s.ID, Name: s.Name, System: s.System})
		for _, d := range s.Disks {
			p, more := part[d]
			if !more {
				p = Known{In: s.ID, Spare: s.Spare}
			}
			p.Spare = min(p.Spare, s.Spare) // two storages on one disk: the weaker one counts
			p.System = p.System || s.System && len(s.Disks) == 1
			part[d] = p
		}
	}
	for _, d := range f.Disks.Values {
		p, ok := part[d.ID]
		if !ok {
			i := slices.IndexFunc(known, func(k Known) bool { return k.Kind == "disk" && k.ID == d.ID })
			switch {
			case i >= 0 && !complete(f, known[i].In):
				p = known[i] // it left its storage because of a fault, or the storage is not here
			case d.Outside:
				continue
			}
		}
		seen = append(seen, Known{Kind: "disk", ID: d.ID, Serial: d.Serial, Size: d.Size, In: p.In, Spare: p.Spare, System: p.System})
	}
	return seen
}

// complete says that a storage is here and misses no disk.
func complete(f look.Facts, id string) bool {
	return slices.ContainsFunc(f.Storages.Values, func(s look.Storage) bool { return s.ID == id && s.Have >= s.Want })
}

// Replaced gives the disks that are gone and that nobody misses: their storage is
// complete without them.
func Replaced(f look.Facts, known []Known) (ids []string) {
	if f.Disks.Problem != "" || f.Storages.Problem != "" {
		return nil
	}
	for _, k := range known {
		here := slices.ContainsFunc(f.Disks.Values, func(d look.Disk) bool { return d.ID == k.ID })
		part := slices.ContainsFunc(f.Storages.Values, func(s look.Storage) bool { return slices.Contains(s.Disks, k.ID) })
		if k.Kind == "disk" && !here && !part && complete(f, k.In) {
			ids = append(ids, k.ID)
		}
	}
	return ids
}

func number(n uint64) string { return strconv.FormatUint(n, 10) }

func moment(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.Format(time.RFC3339)
}
