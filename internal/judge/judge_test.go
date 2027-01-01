package judge

import (
	"maps"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tarikbc/KnurlOS/internal/look"
	"github.com/tarikbc/KnurlOS/words"
)

var now = time.Date(2026, 12, 31, 10, 24, 0, 0, time.UTC)

func ago(d time.Duration) time.Time { return now.Add(-d) }

func part[T any](values T) look.Part[T] {
	return look.Part[T]{At: ago(3 * time.Second), Values: values}
}

const day = 24 * time.Hour

// good is a server with one of everything, and all is well.
func good() (look.Facts, []Known) {
	storages := []look.Storage{
		{ID: "root", Name: "System disk", Path: "/", Used: 6, Free: 94, Want: 1, Have: 1, System: true, Fixed: true, Disks: []string{"card"}},
		{ID: "data", Name: "data", Path: "/media/data", Used: 40, Free: 60, Spare: 1, Want: 2, Have: 2, Fixed: true, Disks: []string{"a", "b"}},
	}
	disks := []look.Disk{{ID: "a", Name: "Disk 1", Serial: "7KD2", Size: 12e12, Kind: "hdd"}, {ID: "b", Name: "Disk 2", Serial: "9PX4", Size: 12e12, Kind: "hdd"}, {ID: "card", Name: "System disk", Kind: "card"}}
	f := look.Facts{
		Now: now, Host: "nas", Storages: part(storages), Disks: part(disks),
		Health:   part(map[string]look.Health{"a": {Temp: 36, TempLimit: 55}, "b": {Temp: 37, TempLimit: 55}}),
		Memory:   part(look.Memory{Total: 1000, Used: 400, Free: 600}),
		Apps:     part([]look.App{{ID: "photos", Name: "photos", State: "on", Memory: 90, Since: ago(day)}, {ID: "films", Name: "films", State: "off"}, {ID: "music", Name: "music", State: "starting"}}),
		Machines: part([]look.Machine{{Name: "Debian", On: true, Memory: 50}}),
		Jobs:     part([]look.Job{{ID: "backup.service", Unit: "backup.timer", Name: "Cloud backup", Start: ago(7 * time.Hour), End: ago(6 * time.Hour), Result: "ok", Timer: "on", Every: day.Milliseconds()}}),
		Services: part([]string{}),
	}
	known := Seen(f, nil)
	for i := range known {
		known[i].Name = map[string]string{"a": "Disk 1", "b": "Disk 2", "card": "System disk", "data": "data", "root": "System disk"}[known[i].ID]
		known[i].Last = ago(time.Hour)
	}
	return f, known
}

type change func(f *look.Facts, known *[]Known)

func judged(changes ...change) []Finding {
	f, known := good()
	for _, c := range changes {
		c(&f, &known)
	}
	return Judge(f, known, now)
}

func storage(c func(*look.Storage)) change {
	return func(f *look.Facts, _ *[]Known) { c(&f.Storages.Values[1]) }
}

func health(id string, h look.Health) change {
	return func(f *look.Facts, _ *[]Known) { f.Health.Values[id] = h }
}

func app(c func(*look.App)) change {
	return func(f *look.Facts, _ *[]Known) { c(&f.Apps.Values[0]) }
}

func job(c func(*look.Job)) change {
	return func(f *look.Facts, _ *[]Known) { c(&f.Jobs.Values[0]) }
}

// pull takes a disk out. The storage stays, as md and Btrfs do it.
func pull(ids ...string) change {
	return func(f *look.Facts, _ *[]Known) {
		for _, id := range ids {
			f.Disks.Values = slices.DeleteFunc(f.Disks.Values, func(d look.Disk) bool { return d.ID == id })
			delete(f.Health.Values, id)
		}
	}
}

func noStorage(f *look.Facts, _ *[]Known) { f.Storages.Values = f.Storages.Values[:1] }

func lock(f *look.Facts, _ *[]Known) { f.Disks.Values[0].Locked, f.Disks.Values[1].Locked = true, true }

// short gives a finding in one line: the key, the light, what it is about, and its values.
func short(all []Finding) string {
	var lines []string
	for _, f := range all {
		line := f.Key + " " + f.Light + " " + f.About + " " + f.In
		for _, k := range slices.Sorted(maps.Keys(f.Values)) {
			line += " " + k + "=" + f.Values[k]
		}
		lines = append(lines, strings.Join(strings.Fields(line), " "))
	}
	return strings.Join(lines, "\n")
}

func at(d time.Duration) string { return ago(d).Format(time.RFC3339) }

func TestAllIsWell(t *testing.T) {
	if got := judged(); got == nil || len(got) != 0 { // null in JSON would be no list
		t.Errorf("%#v", got)
	}
}

// Each row is one line of the table in the plan. inside is the same a step
// before the limit: there is nothing to say.
func TestEachFinding(t *testing.T) {
	for _, c := range []struct {
		name   string
		change change
		want   string
		inside change
	}{
		{"looking", func(f *look.Facts, _ *[]Known) {
			f.Health = look.Part[map[string]look.Health]{At: now, Problem: look.Reading}
		}, "looking what=healths", nil},
		{"unseen", func(f *look.Facts, _ *[]Known) { f.Memory.Problem = look.Unreadable }, "unseen warn what=memory", nil},
		{"disk.gone", pull("b"), "disk.gone bad disk:b data date=" + at(time.Hour) + " disk=Disk 2 form=safe serial=9PX4 size=12000000000000", nil},
		{"raid.missing", storage(func(s *look.Storage) { s.Have, s.Spare = 1, 0 }), "raid.missing bad storage:data data n=1 storage=data", nil},
		{"raid.missing, one more can stop", storage(func(s *look.Storage) { s.Want, s.Have, s.Spare = 4, 3, 1 }), "raid.missing bad storage:data data form=more n=1 storage=data", nil},
		{"raid.missing, nobody knows the copies", storage(func(s *look.Storage) { s.Have, s.Spare = 1, -1 }), "raid.missing bad storage:data data form=unknown n=1 storage=data", nil},
		{"storage.gone", noStorage, "storage.gone bad storage:data data date=" + at(time.Hour) + " storage=data", nil},
		{"storage.locked", func(f *look.Facts, k *[]Known) { noStorage(f, k); lock(f, k) }, "storage.locked warn", nil},
		{"storage.readonly", storage(func(s *look.Storage) { s.ReadOnly = true }), "storage.readonly bad storage:data data storage=data", nil},
		{"disk.failing", health("a", look.Health{Failing: true, Bad: 9}), "disk.failing bad disk:a data disk=Disk 1", nil},
		{"storage.full, red", storage(func(s *look.Storage) { s.Used, s.Free = 950, 50 }), "storage.full bad storage:data data free=50 storage=data", nil},
		{"storage.full, amber", storage(func(s *look.Storage) { s.Used, s.Free = 949, 51 }), "storage.full warn storage:data data free=51 storage=data", nil},
		{"storage.full, the first time", storage(func(s *look.Storage) { s.Used, s.Free = 850, 150 }), "storage.full warn storage:data data free=150 storage=data", storage(func(s *look.Storage) { s.Used, s.Free = 849, 151 })},
		{"raid.missing, while Linux checks the files", storage(func(s *look.Storage) { s.Have, s.Spare, s.Work = 1, 0, "check" }), "raid.missing bad storage:data data n=1 storage=data", nil},
		{"raid.copying, one more can stop", storage(func(s *look.Storage) { s.Want, s.Have, s.Spare, s.Work, s.Done = 4, 3, 1, "copy", 1.0/3 }), "raid.copying warn storage:data data form=more percent=0.3333 storage=data", nil},
		{"raid.copying", storage(func(s *look.Storage) { s.Have, s.Spare, s.Work, s.Done = 1, 0, "copy", .4 }), "raid.copying warn storage:data data percent=0.4 storage=data", storage(func(s *look.Storage) { s.Work, s.Done = "copy", .4 })},
		{"storage.faults", storage(func(s *look.Storage) { s.Faults = map[string]uint64{"b": 3} }), "storage.faults warn disk:b data disk=Disk 2 n=3", storage(func(s *look.Storage) { s.Work, s.Done = "check", .4 })},
		{"storage.faults, of a disk that we do not know", storage(func(s *look.Storage) { s.Faults = map[string]uint64{"": 3} }), "storage.faults warn storage:data data disk=data n=3", nil},
		{"disk.old", health("a", look.Health{Temp: 36, TempLimit: 55, Bad: 8}), "disk.old warn disk:a data disk=Disk 1 n=8", nil},
		{"disk.hot", health("a", look.Health{Temp: 55, TempLimit: 55}), "disk.hot warn disk:a data disk=Disk 1 limit=55 temp=55", health("a", look.Health{Temp: 54, TempLimit: 55})},
		{"memory.full", func(f *look.Facts, _ *[]Known) {
			f.Memory.Values = look.Memory{Total: 1000, Used: 951, Free: 49}
			f.Apps.Values[0].Memory = 850
		}, "memory.full warn name=photos size=850", func(f *look.Facts, _ *[]Known) { f.Memory.Values = look.Memory{Total: 1000, Used: 950, Free: 50} }},
		{"apps.off", func(f *look.Facts, _ *[]Known) { f.Apps = look.Part[[]look.App]{At: now, Problem: look.Off} }, "apps.off warn", nil},
		{"app.failing", app(func(a *look.App) { a.State, a.Tries = "failing", 14 }), "app.failing warn app:photos app=photos n=14", nil},
		{"app.stopped", app(func(a *look.App) { a.State, a.Since = "stopped", ago(time.Minute) }), "app.stopped warn app:photos app=photos time=" + at(time.Minute), nil},
		{"app.sick", app(func(a *look.App) { a.State = "sick" }), "app.sick warn app:photos app=photos", nil},
		{"job.failed", job(func(j *look.Job) { j.Result = "failed" }), "job.failed warn job:backup.service job=Cloud backup time=" + at(6*time.Hour), job(func(j *look.Job) { j.Result, j.Timer = "failed", "off" })},
		{"job.late", job(func(j *look.Job) { j.Timer, j.End = "", ago(37*time.Hour+time.Minute) }), "job.late warn job:backup.service every=86400000 job=Cloud backup time=" + at(37*time.Hour+time.Minute), job(func(j *look.Job) { j.Timer, j.End = "", ago(37*time.Hour-time.Minute) })},
		{"job.late, it began and nothing came after that", job(func(j *look.Job) { j.Timer, j.Result, j.Start, j.End = "", "running", ago(40*time.Hour), time.Time{} }), "job.late warn job:backup.service every=86400000 job=Cloud backup time=" + at(40*time.Hour), job(func(j *look.Job) { j.Timer, j.Result, j.Start, j.End = "", "running", ago(time.Hour), time.Time{} })},
		{"job.stopped", job(func(j *look.Job) { j.Timer = "stopped" }), "job.stopped warn job:backup.service job=Cloud backup", job(func(j *look.Job) { j.Timer = "off" })},
		{"service.failed", func(f *look.Facts, _ *[]Known) { f.Services.Values = []string{"smbd"} }, "service.failed warn service=smbd", nil},
		// These say nothing.
		{"a job of systemd is never late", job(func(j *look.Job) { j.End = ago(90 * day) }), "", nil},
		{"a job without a time between two runs", job(func(j *look.Job) { j.Timer, j.Every, j.End = "", 0, ago(90*day) }), "", nil},
		{"a result that nobody knows", job(func(j *look.Job) { j.Result = "unknown" }), "", nil},
		{"a job that did not run yet", job(func(j *look.Job) { j.Result, j.Start, j.End = "never", time.Time{}, time.Time{} }), "", nil},
		{"a disk that sleeps", health("a", look.Health{Asleep: true}), "", nil},
		{"no limit for the temperature", health("a", look.Health{Temp: 90}), "", nil},
		{"no temperature", health("a", look.Health{TempLimit: 55}), "", nil},
		{"a storage on which nobody can count the copies", storage(func(s *look.Storage) { s.Spare = -1 }), "", nil},
	} {
		if got := short(judged(c.change)); got != c.want {
			t.Errorf("%s:\n got %q\nwant %q", c.name, got, c.want)
		}
		if c.inside != nil {
			if got := short(judged(c.inside)); got != "" {
				t.Errorf("%s, one step before: %q", c.name, got)
			}
		}
	}
}

// groups has each group of the facts: its name in the words, and its age.
var groups = []struct {
	what  string
	limit time.Duration
	set   func(f *look.Facts, problem string, at time.Time)
}{
	{"disks", 30 * time.Second, func(f *look.Facts, p string, at time.Time) { f.Disks.Problem, f.Disks.At = p, at }},
	{"disks", 30 * time.Second, func(f *look.Facts, p string, at time.Time) { f.Storages.Problem, f.Storages.At = p, at }},
	{"healths", 90 * time.Second, func(f *look.Facts, p string, at time.Time) { f.Health.Problem, f.Health.At = p, at }},
	{"memory", 30 * time.Second, func(f *look.Facts, p string, at time.Time) { f.Memory.Problem, f.Memory.At = p, at }},
	{"apps", 30 * time.Second, func(f *look.Facts, p string, at time.Time) { f.Apps.Problem, f.Apps.At = p, at }},
	{"machines", 30 * time.Second, func(f *look.Facts, p string, at time.Time) { f.Machines.Problem, f.Machines.At = p, at }},
	{"jobs", 30 * time.Second, func(f *look.Facts, p string, at time.Time) { f.Jobs.Problem, f.Jobs.At = p, at }},
	{"services", 30 * time.Second, func(f *look.Facts, p string, at time.Time) { f.Services.Problem, f.Services.At = p, at }},
}

func TestAllWellNeedsAllGroups(t *testing.T) {
	for i, g := range groups {
		for _, c := range []struct {
			problem string
			at      time.Time
			seen    bool
		}{
			{look.Timeout, now, false}, {look.Unreadable, now, false}, {"something new", now, false}, {"", time.Time{}, false},
			{"", ago(g.limit + time.Second), false}, {"", ago(g.limit), true},
			{"", ago(-6 * time.Second), false}, {"", ago(-4 * time.Second), true}, // the clock went back
		} {
			got := short(judged(func(f *look.Facts, _ *[]Known) { g.set(f, c.problem, c.at) }))
			if want := map[bool]string{false: "unseen warn what=" + g.what}[c.seen]; got != want {
				t.Errorf("group %d (%s), %q, age %v: %q", i, g.what, c.problem, now.Sub(c.at), got)
			}
		}
	}
	got := short(judged(func(f *look.Facts, _ *[]Known) {
		for _, g := range groups {
			g.set(f, look.Timeout, now)
		}
	}))
	if got != "unseen warn what=disks,healths,memory,apps,machines,jobs,services" {
		t.Errorf("all: %q", got)
	}
	got = short(judged(health("b", look.Health{Problem: look.Timeout}), job(func(j *look.Job) { j.Name, j.Result = "Photos, films", "unreadable" })))
	if got != "unseen warn what=health:Disk 2,job:Photos  films" && got != "unseen warn what=health:Disk 2,job:Photos films" {
		t.Errorf("one disk and one file: %q", got)
	}
}

// The first look needs some seconds. A real problem is more important.
func TestFirstLook(t *testing.T) {
	reading := func(f *look.Facts, _ *[]Known) { f.Health.Problem, f.Health.Values = look.Reading, nil }
	failed := func(f *look.Facts, _ *[]Known) { f.Services.Values = []string{"smbd"} }
	if got := short(judged(reading)); got != "looking what=healths" {
		t.Error(got)
	}
	if got := short(judged(reading, failed)); got != "service.failed warn service=smbd" {
		t.Error(got)
	}
	late := func(f *look.Facts, _ *[]Known) { f.Health.Problem = look.Timeout }
	if got := short(judged(late, health("b", look.Health{Problem: look.Timeout}))); got != "unseen warn what=healths" {
		t.Error(got)
	}
}

func TestAbsentIsNotAProblem(t *testing.T) {
	if got := short(judged(func(f *look.Facts, _ *[]Known) {
		f.Apps = look.Part[[]look.App]{At: now, Problem: look.Absent}
		f.Machines = look.Part[[]look.Machine]{At: now, Problem: look.Absent}
		f.Jobs = part([]look.Job{})
		f.Health = part(map[string]look.Health{})
	})); got != "" {
		t.Error(got)
	}
}

func TestOrder(t *testing.T) {
	got := judged(
		func(f *look.Facts, _ *[]Known) { f.Services.Values = []string{"smbd"} },
		app(func(a *look.App) { a.State = "sick" }),
		health("b", look.Health{Temp: 60, TempLimit: 55, Bad: 8}),
		func(f *look.Facts, _ *[]Known) { f.Machines.Problem = look.Timeout },
		storage(func(s *look.Storage) { s.Used, s.Free = 97, 3 }),
		health("a", look.Health{Failing: true}),
	)
	var keys []string
	for _, f := range got {
		keys = append(keys, f.Key)
	}
	if want := "disk.failing storage.full unseen disk.old disk.hot app.sick service.failed"; strings.Join(keys, " ") != want {
		t.Errorf("%q", keys)
	}
}

func TestOneCauseOneFinding(t *testing.T) {
	missing := storage(func(s *look.Storage) { s.Have, s.Spare = 1, 0 })
	off := func(f *look.Facts, _ *[]Known) {
		f.Apps.Problem = look.Off
		f.Apps.Values[0].State = "stopped"
	}
	for _, c := range []struct {
		name string
		got  []Finding
		want string
	}{
		{"a disk that is gone, and its storage misses one", judged(pull("b"), missing), "disk.gone"},
		{"a disk that is gone, and its storage too", judged(pull("b"), noStorage), "disk.gone"},
		{"locked disks have no storage", judged(lock, noStorage), "storage.locked"},
		{"Docker is off, so all apps are off", judged(off), "apps.off"},
		{"a disk that fails also has bad parts", judged(health("a", look.Health{Failing: true, Bad: 100})), "disk.failing"},
	} {
		if len(c.got) != 1 || c.got[0].Key != c.want {
			t.Errorf("%s: %q", c.name, short(c.got))
		}
	}
}

// The kernel can need minutes to see that a disk was pulled out.
func TestPulledDisk(t *testing.T) {
	f, known := good()
	pull("b")(&f, &known)
	if s := f.Storages.Values[1]; s.Have != 2 {
		t.Fatal("md must still say 2 of 2")
	}
	if got := Judge(f, known, now); len(got) != 1 || got[0].Key != "disk.gone" || got[0].About != "disk:b" {
		t.Error(short(got))
	}
}

func TestUnreadIsNotGone(t *testing.T) {
	for _, c := range []change{
		func(f *look.Facts, _ *[]Known) { f.Disks = look.Part[[]look.Disk]{At: now, Problem: look.Timeout} },
		func(f *look.Facts, _ *[]Known) {
			f.Storages = look.Part[[]look.Storage]{At: now, Problem: look.Timeout}
		},
		func(f *look.Facts, _ *[]Known) { f.Disks.Values, f.Disks.At = nil, ago(time.Minute) },
	} {
		if got := short(judged(c)); got != "unseen warn what=disks" {
			t.Error(got)
		}
	}
}

// What we knew before a group hangs stays: a disk that fails does not become good.
func TestLastValuesStay(t *testing.T) {
	got := short(judged(health("a", look.Health{Failing: true}), func(f *look.Facts, _ *[]Known) { f.Health.Problem, f.Health.At = look.Timeout, ago(5*time.Minute) }))
	if got != "disk.failing bad disk:a data disk=Disk 1\nunseen warn what=healths" {
		t.Error(got)
	}
}

func TestOutsideDisk(t *testing.T) {
	with := func(fixed, locked bool) (look.Facts, []Known) {
		f, _ := good()
		f.Disks.Values = append(f.Disks.Values, look.Disk{ID: "usb", Name: "Stick", Outside: true, Locked: locked})
		if !locked {
			f.Storages.Values = append(f.Storages.Values, look.Storage{ID: "box", Name: "box", Used: 1, Free: 9, Want: 1, Have: 1, Fixed: fixed, Disks: []string{"usb"}})
		}
		return f, Seen(f, nil)
	}
	f, known := with(false, false)
	if slices.ContainsFunc(known, func(k Known) bool { return k.ID == "usb" || k.ID == "box" }) {
		t.Errorf("a USB stick may go: %+v", known)
	}
	if f, known = with(false, true); short(Judge(f, known, now)) != "" {
		t.Errorf("a closed USB stick: %s", short(Judge(f, known, now)))
	}
	f, known = with(false, false)
	f.Storages.Values[2].ReadOnly, f.Storages.Values[2].Free = true, 0 // a stick with an installer
	if got := short(Judge(f, known, now)); got != "" {
		t.Errorf("a full USB stick: %s", got)
	}
	_, known = with(true, false)
	f, _ = good()
	if got := Judge(f, known, now); len(got) != 1 || got[0].Key != "disk.gone" || got[0].About != "disk:usb" {
		t.Errorf("a USB box of /etc/fstab: %s", short(got))
	}
	// The box is there, but its file system is not.
	f, known = with(true, false)
	f.Storages.Values = f.Storages.Values[:2]
	if got := Judge(f, known, now); len(got) != 1 || got[0].Key != "storage.gone" || got[0].About != "storage:box" {
		t.Errorf("its storage: %s", short(got))
	}
	f.Disks.Values[3].Locked = true
	if got := short(Judge(f, known, now)); got != "storage.locked warn" {
		t.Errorf("it is closed: %s", got)
	}
}

func TestSafeOrNot(t *testing.T) {
	spare := func(id string, n int) change {
		return func(_ *look.Facts, known *[]Known) {
			for i := range *known {
				if (*known)[i].ID == id {
					(*known)[i].Spare = n
				}
			}
		}
	}
	for _, c := range []struct {
		name string
		got  []Finding
		safe string
	}{
		{"another copy", judged(pull("b")), "safe"},
		{"no other copy", judged(spare("b", 0), pull("b")), ""},
		{"nobody knows", judged(spare("b", -1), pull("b")), ""},
		{"two of two are gone", judged(pull("a", "b")), " "},
		{"the second one goes some days later", judged(spare("b", 0), pull("a", "b")), " "},
		{"nobody knows it of one of them", judged(spare("a", 2), spare("b", -1), pull("a", "b")), " "},
		{"two of three copies are gone, one after the other", judged(spare("a", 2), spare("b", 1), pull("a", "b")), "safe safe"},
		{"two of three copies are gone", judged(spare("a", 2), spare("b", 2), pull("a", "b")), "safe safe"},
	} {
		var forms []string
		for _, f := range c.got {
			forms = append(forms, f.Values["form"])
		}
		if strings.Join(forms, " ") != c.safe {
			t.Errorf("%s: %s", c.name, short(c.got))
		}
	}
}

func TestSeen(t *testing.T) {
	f, known := good()
	find := func(id string, all []Known) *Known {
		if i := slices.IndexFunc(all, func(k Known) bool { return k.ID == id }); i >= 0 {
			return &all[i]
		}
		return nil
	}
	if len(known) != 5 {
		t.Fatalf("%+v", known)
	}
	if k := find("b", known); k.Kind != "disk" || k.In != "data" || k.Spare != 1 || k.Serial != "9PX4" || k.Size != 12e12 {
		t.Errorf("%+v", k)
	}

	if !find("card", known).System || find("a", known).System {
		t.Errorf("the disk of the system: %+v", known)
	}
	both := f
	both.Storages = part([]look.Storage{{ID: "root", System: true, Fixed: true, Spare: 1, Want: 2, Have: 2, Disks: []string{"a", "b"}}})
	if k := find("a", Seen(both, nil)); k.System {
		t.Error("two disks cannot both be the system disk")
	}

	// md throws a disk out, and later somebody pulls it. It still was a good copy.
	storage(func(s *look.Storage) { s.Have, s.Spare, s.Disks = 1, 0, []string{"a"} })(&f, nil)
	seen := Seen(f, known)
	if k := find("b", seen); k.In != "data" || k.Spare != 1 {
		t.Errorf("thrown out: %+v", k)
	}
	if k := find("a", seen); k.Spare != 0 {
		t.Errorf("the last copy: %+v", k)
	}
	// Another disk takes its place.
	storage(func(s *look.Storage) { s.Have, s.Spare, s.Disks = 2, 1, []string{"a", "c"} })(&f, nil)
	if k := find("b", Seen(f, seen)); k.In != "" {
		t.Errorf("not a part any more: %+v", k)
	}

	// The storage is not here: nobody knows more than before.
	f, known = good()
	noStorage(&f, nil)
	if k := find("b", Seen(f, known)); k.In != "data" || k.Spare != 1 {
		t.Errorf("without the storage: %+v", k)
	}
	// A new file system on the same disks: the old one is not gone, it is history.
	f.Storages.Values = append(f.Storages.Values, look.Storage{ID: "new", Name: "new", Used: 1, Free: 9, Spare: 1, Want: 2, Have: 2, Disks: []string{"a", "b"}})
	seen = append(Seen(f, known), *find("data", known))
	if got := short(Judge(f, seen, now)); got != "" {
		t.Errorf("a new file system: %s", got)
	}

	// A group that cannot be read teaches nothing.
	f, known = good()
	f.Disks.Problem = look.Timeout
	if seen := Seen(f, known); len(seen) != 0 {
		t.Errorf("%+v", seen)
	}
}

func TestMemoryNames(t *testing.T) {
	full := func(f *look.Facts, _ *[]Known) { f.Memory.Values = look.Memory{Total: 1000, Used: 990, Free: 10} }
	for _, c := range []struct {
		name   string
		change change
		want   string
	}{
		{"a machine", func(f *look.Facts, _ *[]Known) { f.Machines.Values[0].Memory = 700 }, "name=Debian size=700"},
		{"the rest of the server", func(*look.Facts, *[]Known) {}, "form=rest size=850"},
		{"the apps cannot be read", func(f *look.Facts, _ *[]Known) { f.Apps.Problem = look.Timeout }, "form=free size=10"},
		{"the machines cannot be read", func(f *look.Facts, _ *[]Known) { f.Machines.Problem = look.Timeout }, "form=free size=10"},
		{"no Docker", func(f *look.Facts, _ *[]Known) { f.Apps = look.Part[[]look.App]{At: now, Problem: look.Absent} }, "form=rest size=940"},
	} {
		got := short(judged(full, c.change))
		if !strings.Contains(got, "memory.full warn "+c.want) {
			t.Errorf("%s: %s", c.name, got)
		}
	}
}

// Another disk took the place of the one that is gone: nobody misses it.
func TestReplaced(t *testing.T) {
	f, known := good()
	pull("b")(&f, &known)
	if ids := Replaced(f, known); len(ids) != 0 {
		t.Errorf("the storage still lists it: %v", ids)
	}
	degraded := storage(func(s *look.Storage) { s.Have, s.Spare, s.Disks = 1, 0, []string{"a"} })
	degraded(&f, nil)
	if ids := Replaced(f, known); len(ids) != 0 {
		t.Errorf("the storage misses it: %v", ids)
	}
	storage(func(s *look.Storage) { s.Have, s.Spare, s.Disks = 2, 1, []string{"a", "c"} })(&f, nil)
	if ids := Replaced(f, known); !slices.Equal(ids, []string{"b"}) {
		t.Errorf("a new disk: %v", ids)
	}
	still, before := good()
	still.Storages = f.Storages
	if ids := Replaced(still, before); len(ids) != 0 {
		t.Errorf("the old disk is still in the server: %v", ids)
	}
	for _, blind := range []change{
		func(f *look.Facts, _ *[]Known) { f.Disks.Problem = look.Timeout },
		func(f *look.Facts, _ *[]Known) { f.Storages.Problem = look.Timeout },
		noStorage,
	} {
		g := f
		blind(&g, nil)
		if ids := Replaced(g, known); len(ids) != 0 {
			t.Errorf("nobody can say it: %v", ids)
		}
	}
}

// One locked disk does not explain why another storage is not here.
func TestLockedHidesOnlyItsOwn(t *testing.T) {
	got := short(judged(noStorage, func(f *look.Facts, _ *[]Known) { f.Disks.Values[2].Locked = true }))
	if want := "storage.gone bad storage:data data date=" + at(time.Hour) + " storage=data\nstorage.locked warn"; got != want {
		t.Error(got)
	}
}

// Two storages can be on one disk. The files of the weaker one are not safe.
func TestTwoStoragesOnOneDisk(t *testing.T) {
	f, _ := good()
	f.Storages.Values = append(f.Storages.Values, look.Storage{ID: "loose", Name: "loose", Used: 1, Free: 9, Want: 1, Have: 1, Disks: []string{"b"}})
	known := Seen(f, nil)
	pull("b")(&f, nil)
	if got := Judge(f, known, now); len(got) != 1 || got[0].Values["form"] != "" {
		t.Error(short(got))
	}
}

// Each finding has its words, and each place in them gets a value.
func TestFindingsHaveWords(t *testing.T) {
	place := regexp.MustCompile(`\{(\w+)\}`)
	forms := map[string][]string{
		"disk.gone": {"safe"}, "raid.missing": {"more", "unknown"}, "raid.copying": {"more", "unknown"}, "memory.full": {"rest", "free"},
	}
	values := map[string]string{
		"looking": "what", "unseen": "what", "disk.gone": "disk serial date size", "raid.missing": "storage n", "storage.gone": "storage date",
		"storage.readonly": "storage", "disk.failing": "disk", "storage.full": "storage free", "raid.copying": "storage percent",
		"storage.faults": "disk n", "disk.old": "disk n", "disk.hot": "disk temp limit", "memory.full": "name size",
		"app.failing": "app n", "app.stopped": "app time", "app.sick": "app",
		"job.failed": "job time", "job.late": "job time every", "job.stopped": "job", "service.failed": "service",
	}
	for _, key := range Keys {
		parts := append([]string{"title", "text"}, forms[key]...)
		if key != "looking" && key != "unseen" {
			parts = append(parts, "do")
		}
		for _, part := range parts {
			text := words.T(key + "." + part)
			if text == key+"."+part {
				t.Errorf("%s has no words", text)
			}
			for _, m := range place.FindAllStringSubmatch(text, -1) {
				if !slices.Contains(strings.Fields(values[key]), m[1]) || part == "rest" && m[1] == "name" || part == "free" && m[1] == "name" {
					t.Errorf("%s.%s: nobody gives {%s}", key, part, m[1])
				}
			}
		}
	}
	for _, g := range groups {
		if words.T("what."+g.what) == "what."+g.what {
			t.Errorf("no words for %s", g.what)
		}
	}
}
