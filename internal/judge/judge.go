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
	In     []string          `json:"in"`    // the storages that it belongs to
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
	In     []Place // of a disk: the storages on it
	Last   time.Time

	// What the disk said about itself the last time. Read is zero if it never did.
	Failing bool
	Bad     uint64
	Read    time.Time
}

// Place is a storage, as it was when the disk was here.
type Place struct {
	Storage string
	Spare   int // how many disks could stop
	Disks   int // how many disks it had
}

// Keys has all findings, the most important first. In a list, red comes before
// amber.
var Keys = []string{
	"looking", "asleep", "unseen",
	"disk.gone", "raid.missing", "storage.gone", "storage.locked", "storage.readonly", "disk.failing", "storage.full",
	"raid.copying", "storage.faults", "disk.old", "disk.hot", "memory.full",
	"apps.off", "app.failing", "app.stopped", "app.sick",
	"job.failed", "job.skipped", "job.late", "job.stopped", "service.failed",
	"address.unreachable", "address.missing", "address.ended", "address.ends",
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
		c.add("unseen", warn, "", nil, "what", strings.Join(c.unseen, ","))
	}
	if len(c.all) == 0 && len(c.reading) > 0 {
		c.add("looking", "", "", nil, "what", strings.Join(c.reading, ","))
	}
	if len(c.all) == 0 && len(c.asleep) > 0 {
		c.add("asleep", "", "", nil, "what", strings.Join(c.asleep, ","))
	}
	sortFindings(c.all)
	return c.all
}

func sortFindings(all []Finding) {
	slices.SortStableFunc(all, func(a, b Finding) int {
		return cmp.Or(cmp.Compare(rank(a), rank(b)), cmp.Compare(slices.Index(Keys, a.Key), slices.Index(Keys, b.Key)))
	})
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

	names   map[string]string // of the disks that are here
	missing map[string]int    // disks that are gone, by their storage
	all     []Finding

	unseen, reading []string
	asleep          []string // disks that never said how they are

	seesDisks, seesHealth, seesMemory, seesApps, seesMachines, seesJobs, seesServices bool
}

func (c *court) add(key, light, about string, in []string, pairs ...string) {
	values := map[string]string{}
	for i := 0; i < len(pairs); i += 2 {
		if pairs[i+1] != "" {
			values[pairs[i]] = pairs[i+1]
		}
	}
	c.all = append(c.all, Finding{key, light, about, append([]string{}, in...), values})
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

// blind adds one thing that has no values.
func (c *court) blind(kind, name string) { c.unseen = append(c.unseen, one(kind, name)) }

// one thing of a kind, for a list with commas. So its name has none.
func one(kind, name string) string { return kind + ":" + strings.ReplaceAll(name, ",", " ") }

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
		if _, ok := here[k.ID]; k.Kind != "disk" || ok {
			continue
		}
		for _, p := range k.In {
			c.missing[p.Storage]++
			spare[p.Storage] = max(spare[p.Storage], p.Spare)
			unsure[p.Storage] = unsure[p.Storage] || p.Spare < 0
		}
	}
	// form says how the files of a storage are without the disks that are gone.
	form := func(id string) string {
		s := c.storage(id)
		switch {
		case s != nil && s.Lost:
			return "lost"
		case s != nil && s.Want-s.Have >= c.missing[id]: // it misses them too, so it knows best
			return map[bool]string{true: "safe"}[s.Spare >= 0]
		}
		return map[bool]string{true: "safe"}[!unsure[id] && c.missing[id] <= spare[id]]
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
		var in, forms []string
		for _, p := range k.In {
			in, forms = append(in, p.Storage), append(forms, form(p.Storage))
		}
		worst := ""
		switch {
		case slices.Contains(forms, "lost"):
			worst = "lost"
		case len(forms) > 0 && !slices.Contains(forms, ""):
			worst = "safe"
		}
		c.add("disk.gone", bad, "disk:"+k.ID, in, "disk", k.Name, "serial", k.Serial, "size", number(k.Size), "date", moment(k.Last), "form", worst)
	}
	for _, d := range c.Disks.Values {
		locked = locked || d.Locked && !d.Outside
	}
	if locked {
		c.add("storage.locked", warn, "", nil)
	}
	for _, k := range c.known {
		if k.Kind != "storage" || c.storage(k.ID) != nil {
			continue
		}
		words := ""
		if c.missing[k.ID] > 0 {
			if form(k.ID) != "safe" {
				continue // it cannot be here without this disk, and the disk has its own finding
			}
			words = "other"
		}
		disks, closed := 0, false
		for _, d := range c.known {
			if d.Kind == "disk" && d.place(k.ID) != nil {
				disks++
				closed = closed || here[d.ID].Locked
			}
		}
		// Without a disk it is an old file system: another one took its place.
		if disks > 0 && !closed {
			c.add("storage.gone", bad, "storage:"+k.ID, []string{k.ID}, "storage", k.Name, "date", moment(k.Last), "form", words)
		}
	}
}

func (c *court) storage(id string) *look.Storage {
	if i := slices.IndexFunc(c.Storages.Values, func(s look.Storage) bool { return s.ID == id }); i >= 0 {
		return &c.Storages.Values[i]
	}
	return nil
}

// in gives the storages on a disk that is here.
func (c *court) in(disk string) (all []string) {
	for _, s := range c.Storages.Values {
		if slices.Contains(s.Disks, disk) {
			all = append(all, s.ID)
		}
	}
	return all
}

func (c *court) storages() {
	for _, s := range c.Storages.Values {
		about := "storage:" + s.ID
		form := "" // one more disk can take files with it
		switch {
		case s.Lost:
			form = "lost"
		case s.Spare < 0:
			form = "unknown"
		case s.Spare > 0:
			form = "more"
		}
		switch n := s.Want - s.Have - c.missing[s.ID]; { // without the disks that have their own finding
		case s.Have >= s.Want:
		case s.Work == "copy" && !s.Lost:
			c.add("raid.copying", warn, about, []string{s.ID}, "storage", s.Name, "percent", strconv.FormatFloat(s.Done, 'g', 4, 64), "form", form)
		case n > 0:
			c.add("raid.missing", bad, about, []string{s.ID}, "storage", s.Name, "n", strconv.Itoa(n), "form", form)
		}
		if !guest(s, c.Disks.Values) {
			if s.Problem != "" {
				c.blind("storage", s.Name)
			}
			if s.ReadOnly {
				c.add("storage.readonly", bad, about, []string{s.ID}, "storage", s.Name)
			}
			if full := s.Full(); full >= fullWarn {
				light := warn
				if full >= fullBad {
					light = bad
				}
				c.add("storage.full", light, about, []string{s.ID}, "storage", s.Name, "free", number(s.Free))
			}
		}
		// Report unrepaired damage once for the whole set, including when
		// the kernel supplied no per-disk counters. Never infer a repair.
		switch s.Care {
		case "damage":
			c.add("storage.faults", bad, about, []string{s.ID}, "disk", s.Name, "n", "1", "form", "lost")
			continue
		case "repaired":
			continue
		}
		for _, d := range slices.Sorted(maps.Keys(s.Faults)) {
			about, name := about, s.Name
			if c.names[d] != "" {
				about, name = "disk:"+d, c.names[d]
			}
			c.add("storage.faults", warn, about, []string{s.ID}, "disk", name, "n", number(s.Faults[d]))
		}
	}
}

func (c *court) health() {
	for _, d := range c.Disks.Values {
		h, about, in := c.Health.Values[d.ID], "disk:"+d.ID, c.in(d.ID)
		if h.Problem != "" && c.seesHealth {
			c.blind("health", d.Name)
		}
		if h.Asleep && h.Read.IsZero() {
			c.asleep = append(c.asleep, one("health", d.Name))
		}
		form := "" // or it said this some time ago, and says nothing now
		if !h.Read.IsZero() {
			form = "before"
		}
		switch {
		case h.Failing:
			c.add("disk.failing", bad, about, in, "disk", d.Name, "date", moment(h.Read), "form", form)
		case h.Bad > 0:
			c.add("disk.old", warn, about, in, "disk", d.Name, "n", number(h.Bad), "date", moment(h.Read), "form", form)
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
		c.add("memory.full", warn, "", nil, "form", "free", "size", number(m.Free))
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
		c.add("memory.full", warn, "", nil, "form", "rest", "size", number(rest))
		return
	}
	c.add("memory.full", warn, "", nil, "name", name, "size", number(most))
}

func (c *court) apps() {
	if c.Apps.Problem == look.Off {
		c.add("apps.off", warn, "", nil)
		return
	}
	for _, a := range c.Apps.Values {
		switch about := "app:" + a.ID; a.State {
		case "failing":
			c.add("app.failing", warn, about, nil, "app", a.Name, "n", strconv.Itoa(a.Tries))
		case "stopped":
			c.add("app.stopped", warn, about, nil, "app", a.Name, "time", moment(a.Since))
		case "sick":
			c.add("app.sick", warn, about, nil, "app", a.Name)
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
			c.add("job.failed", warn, about, nil, "job", j.Name, "time", moment(last))
		case !j.Skipped.IsZero() && j.Timer != "off":
			c.add("job.skipped", warn, about, nil, "job", j.Name, "time", moment(j.Skipped))
		// systemd starts its own jobs. Only a script on another timer can forget one.
		case j.Timer == "" && every > 0 && !last.IsZero() && c.now.Sub(last) > every+every/2+time.Hour:
			c.add("job.late", warn, about, nil, "job", j.Name, "every", strconv.FormatInt(j.Every, 10), "time", moment(last))
		}
		if j.Timer == "stopped" {
			c.add("job.stopped", warn, about, nil, "job", j.Name)
		}
	}
	for _, s := range c.Services.Values {
		c.add("service.failed", warn, "", nil, "service", s)
	}
}

/* ---------- What to know for the next time ---------- */

// guest says that a storage is on USB or on a memory card, and /etc/fstab does not
// name it: it may go at any time.
func guest(s look.Storage, disks []look.Disk) bool {
	return !s.Fixed && !s.System && slices.ContainsFunc(disks, func(d look.Disk) bool { return d.Outside && slices.Contains(s.Disks, d.ID) })
}

// place gives the storage that a disk had, or nil.
func (k Known) place(storage string) *Place {
	if i := slices.IndexFunc(k.In, func(p Place) bool { return p.Storage == storage }); i >= 0 {
		return &k.In[i]
	}
	return nil
}

func find(known []Known, disk string) (k Known, ok bool) {
	i := slices.IndexFunc(known, func(k Known) bool { return k.Kind == "disk" && k.ID == disk })
	if i < 0 {
		return Known{}, false
	}
	return known[i], true
}

// Seen gives the disks and the storages that are here now and must not go without
// a word. known is what we had before.
func Seen(f look.Facts, known []Known) []Known {
	if f.Disks.Problem != "" || f.Storages.Problem != "" {
		return nil // what we cannot see teaches nothing
	}
	var seen []Known
	part, system := map[string][]Place{}, map[string]bool{}
	for _, s := range f.Storages.Values {
		if guest(s, f.Disks.Values) {
			continue
		}
		seen = append(seen, Known{Kind: "storage", ID: s.ID, Name: s.Name, System: s.System})
		for _, d := range s.Disks {
			part[d] = append(part[d], Place{s.ID, s.Spare, s.Want})
			system[d] = system[d] || s.System && len(s.Disks) == 1
		}
	}
	for _, d := range f.Disks.Values {
		old, was := find(known, d.ID)
		in := places(f, part[d.ID], old)
		// A disk outside may go, if it has none of our storages.
		if d.Early || d.Outside && len(in) == 0 && (!was || len(old.In) > 0) {
			continue
		}
		k := Known{Kind: "disk", ID: d.ID, Serial: d.Serial, Size: d.Size, In: in, System: system[d.ID], Failing: old.Failing, Bad: old.Bad, Read: old.Read}
		if h, ok := f.Health.Values[d.ID]; ok && f.Health.Problem == "" && says(h) {
			k.Failing, k.Bad, k.Read = h.Failing, h.Bad, f.Health.At
		}
		seen = append(seen, k)
	}
	return seen
}

// places gives the storages of a disk: those of now, and those that it had before
// and that are not here.
func places(f look.Facts, now []Place, old Known) []Place {
	in := slices.Clone(now)
	another := slices.ContainsFunc(now, func(p Place) bool { return old.place(p.Storage) == nil })
	for _, p := range old.In {
		switch {
		case slices.ContainsFunc(now, func(n Place) bool { return n.Storage == p.Storage }):
		case complete(f, p): // it left this storage, and nothing is missing
		case another && !present(f, p.Storage): // a new file system took its place
		default: // a fault threw it out, or the storage is not here
			in = append(in, p)
		}
	}
	slices.SortFunc(in, func(a, b Place) int { return strings.Compare(a.Storage, b.Storage) })
	return in
}

func present(f look.Facts, id string) bool {
	return slices.ContainsFunc(f.Storages.Values, func(s look.Storage) bool { return s.ID == id })
}

// complete says that a storage is here and misses no disk. Some storages do not
// know how many they should have. Then it needs as many as it had before.
func complete(f look.Facts, p Place) bool {
	return slices.ContainsFunc(f.Storages.Values, func(s look.Storage) bool {
		return s.ID == p.Storage && s.Have >= s.Want && (s.Counted || s.Have >= p.Disks)
	})
}

// says tells if a disk said how it is in this look.
func says(h look.Health) bool { return h.Problem == "" && !h.Asleep && h.Read.IsZero() }

// Recall gives a disk that says nothing now what it said the last time. Without
// this, a disk that fails is good again when it sleeps.
func Recall(f *look.Facts, known []Known) {
	all := maps.Clone(f.Health.Values)
	if all == nil {
		all = map[string]look.Health{}
	}
	for _, d := range f.Disks.Values {
		k, _ := find(known, d.ID)
		h, ok := all[d.ID]
		if k.Read.IsZero() || ok && says(h) {
			continue
		}
		if !ok && f.Health.Problem == "" { // it had values before
			h.Problem = look.Unreadable
		}
		h.Failing, h.Bad, h.Read = k.Failing, k.Bad, k.Read
		all[d.ID] = h
	}
	f.Health.Values = all
}

// Replaced gives the disks that are gone and that nobody misses: all their
// storages are complete without them.
func Replaced(f look.Facts, known []Known) (ids []string) {
	if f.Disks.Problem != "" || f.Storages.Problem != "" {
		return nil
	}
	for _, k := range known {
		here := slices.ContainsFunc(f.Disks.Values, func(d look.Disk) bool { return d.ID == k.ID })
		part := slices.ContainsFunc(f.Storages.Values, func(s look.Storage) bool { return slices.Contains(s.Disks, k.ID) })
		misses := slices.ContainsFunc(k.In, func(p Place) bool { return !complete(f, p) })
		if k.Kind == "disk" && !here && !part && len(k.In) > 0 && !misses {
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
