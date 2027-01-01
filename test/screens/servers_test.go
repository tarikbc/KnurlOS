package screens

import (
	"slices"
	"time"

	"github.com/tarikbc/KnurlOS/internal/look"
)

// The example servers. All names are invented. Their clock always says the same
// time, so each text of the page must come from the clock of the server.
var clock = time.Date(2026, 12, 31, 10, 24, 0, 0, time.Local)

const (
	gb  = 1_000_000_000
	tb  = 1000 * gb
	mib = 1 << 20
	day = 24 * time.Hour
)

// at gives a time some days before today, at hour:minute.
func at(days, hour, minute int) time.Time {
	return time.Date(2026, 12, 31-days, hour, minute, 0, 0, time.Local)
}

func good[T any](values T) look.Part[T] { return look.Part[T]{At: clock, Values: values} }

func hdd(n int) look.Disk {
	serial := []string{"7KD2", "9PX4", "3MT8", "5RW1"}[n-1]
	return look.Disk{ID: "wd" + serial, Model: "Hard disk 12 TB", Serial: serial, Size: 12 * tb, Kind: "hdd"}
}

func healthy(temp int) look.Health { return look.Health{Temp: temp, TempLimit: 65, Hours: 1204} }

func app(name string, memory uint64, ports ...int) look.App {
	return look.App{ID: name, Name: name, Image: name + "/server:2", State: "on", Since: clock.Add(-4 * day), Memory: memory * mib, Ports: ports, Containers: []string{name}}
}

func job(id, name string, start, end time.Time) look.Job {
	return look.Job{ID: id + ".service", Unit: id + ".timer", Name: name, Start: start, End: end, Next: at(-1, 3, 30), Result: "ok", Timer: "on", Every: day.Milliseconds()}
}

var card = look.Disk{ID: "emmc", Model: "eMMC 64 GB", Serial: "0x1a2b", Size: 62 * gb, Kind: "card"}

// aServer is a server where all is well, with the changes that a test wants.
func aServer(changes ...func(f *look.Facts)) *look.Facts {
	f := &look.Facts{
		Now: clock, Host: "nas",
		Storages: good([]look.Storage{
			{ID: "data", Name: "data", Path: "/media/data", Kind: "btrfs", Layers: []string{"md RAID 1", "Btrfs"}, Used: 5600 * gb, Free: 6400 * gb, Spare: 1, Want: 2, Have: 2, Counted: true, Fixed: true, Disks: []string{hdd(1).ID, hdd(2).ID}},
			{ID: "root", Path: "/", Kind: "ext4", Layers: []string{"ext4"}, Used: 6200 * gb / 1000, Free: 48 * gb, Want: 1, Have: 1, Counted: true, System: true, Fixed: true, Disks: []string{card.ID}},
		}),
		Disks:  good([]look.Disk{hdd(1), hdd(2), card}),
		Health: good(map[string]look.Health{hdd(1).ID: healthy(36), hdd(2).ID: healthy(37)}),
		Memory: good(look.Memory{Total: 16384 * mib, Used: 7100 * mib, Free: 9284 * mib}),
		Apps: good([]look.App{
			app("immich", 1430, 2283), app("jellyfin", 610, 8096), app("home-assistant", 480, 8123), app("paperless-ngx", 690, 8010),
			app("syncthing", 95, 8384, 22000), app("vaultwarden", 40, 8222),
			{ID: "recipes", Name: "recipes", Image: "example/recipes:3", State: "off", Ports: []int{}, Containers: []string{"recipes"}},
		}),
		Machines: good([]look.Machine{{Name: "Debian", On: true, Memory: 2048 * mib}, {Name: "Windows"}}),
		Jobs: good([]look.Job{
			job("backup", "Cloud backup", at(0, 3, 30), at(0, 4, 12)), job("snapshots", "Snapshots", at(0, 10, 0), at(0, 10, 0)),
			job("scrub", "Check all files", at(3, 2, 0), at(3, 11, 10)), job("photos", "Copy photos", at(1, 22, 0), at(1, 22, 3)),
		}),
		Services: good([]string(nil)),
	}
	f.Jobs.Values[0].Files, f.Jobs.Values[0].Bytes = 214, 1840*gb/1000
	for _, change := range changes {
		change(f)
	}
	return f
}

/* ---------- Changes ---------- */

func almostFull(f *look.Facts) {
	f.Storages.Values[0].Used, f.Storages.Values[0].Free = 11600*gb, 400*gb
}

func oldDisk(f *look.Facts) {
	f.Health.Values[hdd(2).ID] = look.Health{Temp: 61, TempLimit: 60, Hours: 31204, Bad: 8}
}

func appFails(f *look.Facts) {
	a := &f.Apps.Values[6]
	a.State, a.Tries, a.Since = "failing", 14, clock.Add(-2*time.Minute)
}

func backupFails(f *look.Facts) {
	j := &f.Jobs.Values[0]
	j.End, j.Result, j.Files, j.Bytes = at(0, 3, 31), "failed", 0, 0
}

// without takes disks away.
func without(gone ...int) func(f *look.Facts) {
	return func(f *look.Facts) {
		for _, n := range gone {
			id := hdd(n).ID
			f.Disks.Values = slices.DeleteFunc(f.Disks.Values, func(d look.Disk) bool { return d.ID == id })
			delete(f.Health.Values, id)
			s := &f.Storages.Values[0]
			s.Disks = slices.DeleteFunc(s.Disks, func(d string) bool { return d == id })
			s.Have, s.Spare = s.Have-1, s.Spare-1
		}
	}
}

func copying(f *look.Facts) {
	s := &f.Storages.Values[0]
	s.Spare, s.Have, s.Work, s.Done = 0, 1, "copy", .4
}

func fourDisks(f *look.Facts) {
	s := &f.Storages.Values[0]
	s.Layers, s.Want, s.Have, s.Used, s.Free = []string{"Btrfs raid1"}, 4, 4, 14800*gb, 9200*gb
	s.Disks = []string{hdd(1).ID, hdd(2).ID, hdd(3).ID, hdd(4).ID}
	f.Disks.Values = []look.Disk{hdd(1), hdd(2), hdd(3), hdd(4), card}
	f.Health.Values[hdd(3).ID], f.Health.Values[hdd(4).ID] = healthy(38), healthy(35)
}

func oneDisk(f *look.Facts) {
	s := &f.Storages.Values[0]
	s.Layers, s.Kind, s.Spare, s.Want, s.Have, s.Used, s.Free, s.Disks = []string{"ext4"}, "ext4", 0, 1, 1, 1200*gb, 2600*gb, s.Disks[:1]
	f.Disks.Values = []look.Disk{hdd(1), card}
	f.Disks.Values[0].Size = 4 * tb
	delete(f.Health.Values, hdd(2).ID)
	f.Apps.Values = f.Apps.Values[1:2]
	f.Machines = look.Part[[]look.Machine]{At: clock, Problem: look.Absent}
	f.Jobs.Values = nil
}

// plain is a new Debian with nothing on it.
func plain(f *look.Facts) {
	f.Storages.Values, f.Disks.Values, f.Health.Values = f.Storages.Values[1:], f.Disks.Values[2:], nil
	f.Apps, f.Machines = look.Part[[]look.App]{At: clock, Problem: look.Absent}, look.Part[[]look.Machine]{At: clock, Problem: look.Absent}
	f.Jobs.Values = nil
	f.Memory.Values.Used = 640 * mib
}

func locked(f *look.Facts) {
	f.Storages.Values = f.Storages.Values[1:]
	f.Disks.Values[0].Locked, f.Disks.Values[1].Locked = true, true
	for i := range f.Apps.Values {
		f.Apps.Values[i].State, f.Apps.Values[i].Memory = "off", 0
	}
}

func asleep(f *look.Facts) {
	for id := range f.Health.Values {
		f.Health.Values[id] = look.Health{Asleep: true}
	}
}

func diskFails(f *look.Facts) { f.Health.Values[hdd(2).ID] = look.Health{Failing: true, Temp: 41} }

// lost: two of four disks have a fault, and some files had their copies on both.
func lost(f *look.Facts) {
	fourDisks(f)
	without(2)(f)
	s := &f.Storages.Values[0]
	s.Have, s.Spare, s.Lost = 2, 0, true
}

// memoryCard is a small computer with the system on a card in a reader.
func memoryCard(f *look.Facts) {
	plain(f)
	f.Disks.Values[0] = look.Disk{ID: card.ID, Model: "SD64G", Serial: card.Serial, Size: card.Size, Kind: "sd", Outside: true}
}

func cannotMeasure(f *look.Facts) {
	s := &f.Storages.Values[0]
	s.Problem, s.Used, s.Free = look.Unreadable, 0, 0
}

func jobSkipped(f *look.Facts) { f.Jobs.Values[0].Skipped = clock.Add(-2 * time.Hour) }

func firstLook(f *look.Facts) {
	f.Health = look.Part[map[string]look.Health]{Problem: look.Reading}
}

func noApps(f *look.Facts) {
	f.Apps = look.Part[[]look.App]{At: clock, Problem: look.Timeout}
}

func dockerOff(f *look.Facts) {
	f.Apps = look.Part[[]look.App]{At: clock, Problem: look.Off}
}

func serviceFails(f *look.Facts) { f.Services.Values = []string{"smbd"} }

// manyJobs has one job for each thing that a job can say.
func manyJobs(f *look.Facts) {
	backupFails(f)
	f.Jobs.Values = []look.Job{
		f.Jobs.Values[1], f.Jobs.Values[0],
		{ID: "movies.json", Name: "Copy to the other house", Start: at(4, 1, 0), End: at(4, 1, 40), Result: "ok", Every: day.Milliseconds(), Files: 1},
		{ID: "scrub.service", Unit: "scrub.timer", Name: "Check all files", Start: clock.Add(-130 * time.Minute), Next: at(-28, 2, 0), Result: "running", Timer: "on"},
		{ID: "report.service", Unit: "report.timer", Name: "Monthly report", Next: at(-1, 8, 0), Result: "never", Timer: "on"},
		{ID: "old.service", Unit: "old.timer", Name: "Old copy", Start: at(90, 5, 0), End: at(90, 5, 0), Result: "ok", Timer: "off"},
		{ID: "clean.service", Unit: "clean.timer", Name: "Clean up", Start: at(1, 5, 0), End: at(1, 5, 1), Result: "ok", Timer: "stopped"},
	}
}

const evil = `<img src=x onerror="document.title='bad'">`

func longNames(f *look.Facts) {
	photo := app("family-photo-frame-for-the-kitchen", 120, 9001, 9002, 9003, 9004, 9005)
	photo.Image = "registry.example.org/group/family-photo-frame:2026.12.1-alpine"
	f.Apps.Values = append(f.Apps.Values, photo, app(evil, 12, 9100))
	f.Jobs.Values[0].Name = "Copy all documents and photos of the family to the server at the other house"
}

func unknownContents(f *look.Facts) { f.Disks.Values = append(f.Disks.Values, hdd(3)) }

// situations are the screens that must look good at each size.
var situations = []struct {
	name, place, see string
	changes          []func(f *look.Facts)
}{
	{"home", "", allGood, nil},
	{"home-one", "", "did not work", []func(f *look.Facts){backupFails}},
	{"home-four", "", "Almost no space left", []func(f *look.Facts){almostFull, oldDisk, appFails}},
	{"home-gone", "", "Disk 2 is not here", []func(f *look.Facts){without(2)}},
	{"home-copying", "", "The second copy is not ready", []func(f *look.Facts){copying}},
	{"home-locked", "", "The disks are locked", []func(f *look.Facts){locked}},
	{"home-unseen", "", "cannot see everything", []func(f *look.Facts){noApps}},
	{"home-looking", "", "Checking the server", []func(f *look.Facts){firstLook}},
	{"home-four-disks", "", "Disk 4", []func(f *look.Facts){fourDisks}},
	{"home-one-disk", "", "one copy", []func(f *look.Facts){oneDisk}},
	{"home-plain", "", "System disk", []func(f *look.Facts){plain}},
	{"home-asleep", "", "No fault so far", []func(f *look.Facts){asleep}},
	{"home-files-lost", "", "Some files cannot be read any more", []func(f *look.Facts){lost}},
	{"home-skipped", "", "Cloud backup did not run", []func(f *look.Facts){jobSkipped}},
	{"home-memory-card", "", "System disk", []func(f *look.Facts){memoryCard}},
	{"home-many", "", "family-photo-frame", []func(f *look.Facts){longNames}},
	{"disk", "home/disk/wd9PX4", "8 bad parts", []func(f *look.Facts){oldDisk}},
	{"disk-gone", "home/disk/wd9PX4", "Push it in", []func(f *look.Facts){without(2)}},
	{"service", "home/service/smbd", "systemctl status", []func(f *look.Facts){serviceFails}},
	{"apps", "apps", "Virtual machines", nil},
	{"apps-many", "apps", "family-photo-frame", []func(f *look.Facts){longNames}},
	{"apps-off", "apps", "systemctl start docker", []func(f *look.Facts){dockerOff}},
	{"apps-plain", "apps", "Docker is not installed", []func(f *look.Facts){plain}},
	{"app", "apps/recipes", "the database is not there", []func(f *look.Facts){appFails}},
	{"app-long", "apps/family-photo-frame-for-the-kitchen", "9001", []func(f *look.Facts){longNames}},
	{"server", "server", "Disks", nil},
	{"disks", "server/disks", "Two copies", nil},
	{"disks-unknown", "server/disks", "The panel cannot tell if this disk contains files.", []func(f *look.Facts){unknownContents}},
	{"disks-four", "server/disks", "Disk 4", []func(f *look.Facts){fourDisks}},
	{"disks-copying", "server/disks", "40 %", []func(f *look.Facts){copying}},
	{"disks-gone", "server/disks", "Not here", []func(f *look.Facts){without(2)}},
	{"disks-files-lost", "server/disks", "2 disks stopped", []func(f *look.Facts){lost}},
	{"disks-unmeasured", "server/disks", "Nobody can see", []func(f *look.Facts){cannotMeasure}},
	{"disks-asleep", "server/disks", "Sleeps", []func(f *look.Facts){asleep}},
	{"disks-locked", "server/disks", "Locked disks", []func(f *look.Facts){locked}},
	{"jobs", "server/jobs", "Will not run", []func(f *look.Facts){manyJobs}},
	{"job", "server/jobs/backup.service", "refuses the key", []func(f *look.Facts){manyJobs}},
}
