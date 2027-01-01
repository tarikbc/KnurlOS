package look

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// unit is what systemctl says about one unit, in the order of systemd.
func unit(id string, more ...string) string {
	return "Id=" + id + "\n" + strings.Join(more, "\n") + "\n"
}

const clock = "Mon 2006-01-02 15:04:05 MST"

func ago(d time.Duration) string { return time.Now().Add(-d).UTC().Format(clock) }

// systemd answers with these units. journal is by the name of the service.
func systemd(t *testing.T, timers, services, failed string, journal map[string]string) (root, dir string) {
	t.Helper()
	dir = programs(t, map[string]string{
		"systemctl":  `echo "$TZ $*" >>asked; case "$*" in *list-units*) cat failed;; *.timer*) cat timers;; *) cat services;; esac`,
		"journalctl": `echo "$*" >>read; for a; do case "$a" in UNIT=*) cat "journal-${a#UNIT=}" 2>/dev/null;; esac; done; exit 0`,
	})
	put(t, dir, "timers", timers)
	put(t, dir, "services", services)
	put(t, dir, "failed", failed)
	for name, text := range journal {
		put(t, dir, "journal-"+name, text)
	}
	root = t.TempDir()
	for _, block := range strings.Split(timers, "\n\n") {
		id, _, _ := strings.Cut(strings.TrimPrefix(block, "Id="), "\n")
		put(t, root, "etc/systemd/system/"+id, "[Timer]\n")
	}
	put(t, root, "proc/uptime", "3600.00 100.00\n")
	return root, dir
}

func message(id string, before time.Duration) string {
	return fmt.Sprintf(`{"MESSAGE_ID": %q, "__REALTIME_TIMESTAMP": "%d"}`, id, time.Now().Add(-before).UnixMicro()) + "\n"
}

const (
	starting = "7d4958e842da4a758f6c1cdc7b36dcc5"
	finished = "39f53479d3a045ac8e11786248231fbf"
	failed   = "be02cf6855d2428ba40df7e9d022f03d"
	result   = "d9b373ed55a64feb8242e02dbe79a49c"
)

func daily(name string, more ...string) string {
	return unit(name+".timer", append([]string{
		"Unit=" + name + ".service", "NextElapseUSecRealtime=" + ago(-10*time.Hour), "LastTriggerUSec=" + ago(14*time.Hour),
		"TimersCalendar={ OnCalendar=*-*-* 03:30:00 ; next_elapse=" + ago(-10*time.Hour) + " }", "LoadState=loaded", "ActiveState=active", "SubState=waiting", "UnitFileState=enabled"}, more...)...)
}

func service(name string, more ...string) string {
	return unit(name+".service", append([]string{"Type=oneshot", "Description=Job " + name, "ActiveState=inactive", "SubState=dead", "Result=success", "ExecMainStartTimestamp=", "ExecMainExitTimestamp="}, more...)...)
}

func jobsOf(t *testing.T, root string) map[string]Job {
	t.Helper()
	jobs, services := Jobs(context.Background(), root)
	if jobs.Problem != "" || services.Problem != "" {
		t.Fatalf("jobs %q, services %q", jobs.Problem, services.Problem)
	}
	all := map[string]Job{}
	for _, j := range jobs.Values {
		all[j.ID] = j
	}
	return all
}

func near(a time.Time, before time.Duration) bool {
	d := time.Since(a) - before
	return d > -5*time.Second && d < 5*time.Second
}

func TestJobOfToday(t *testing.T) {
	root, dir := systemd(t, daily("a")+"\n"+daily("b"),
		service("a", "ExecMainStartTimestamp="+ago(2*time.Hour), "ExecMainExitTimestamp="+ago(time.Hour))+"\n"+
			service("b", "ExecMainStartTimestamp="+ago(2*time.Hour), "ExecMainExitTimestamp="+ago(time.Hour), "Result=exit-code", "ActiveState=failed"), "[]", nil)
	jobs := jobsOf(t, root)
	a := jobs["a.service"]
	if a.Name != "Job a" || a.Unit != "a.timer" || a.Result != "ok" || a.Timer != "on" || a.Every != (24*time.Hour).Milliseconds() || !near(a.Start, 2*time.Hour) || !near(a.End, time.Hour) || !near(a.Next, -10*time.Hour) {
		t.Errorf("%+v", a)
	}
	if b := jobs["b.service"]; b.Result != "failed" {
		t.Errorf("%+v", b)
	}
	if _, err := os.Stat(filepath.Join(dir, "read")); err == nil {
		t.Error("the journal was read, but systemd knows it all")
	}
	for _, asked := range lines(t, filepath.Join(dir, "asked")) {
		if !strings.HasPrefix(asked, "UTC ") { // else nobody can read the time zone of the answer
			t.Errorf("asked %q", asked)
		}
	}
}

// After a restart, systemd says "success" for a job that did not run since then.
func TestJobAfterRestart(t *testing.T) {
	names := []string{"good", "bad", "stopped", "simple", "simplebad"}
	var timers, services []string
	for _, n := range names {
		timers = append(timers, daily(n))
		kind := "Type=oneshot"
		if strings.HasPrefix(n, "simple") {
			kind = "Type=simple"
		}
		services = append(services, service(n, kind))
	}
	root, dir := systemd(t, strings.Join(timers, "\n"), strings.Join(services, "\n"), "[]", map[string]string{
		"good.service":      message(starting, 21*time.Hour) + message(finished, 20*time.Hour),
		"bad.service":       message(finished, 40*time.Hour) + message(starting, 21*time.Hour) + message(result, 20*time.Hour) + message(failed, 20*time.Hour),
		"stopped.service":   message(finished, 40*time.Hour) + message(starting, 21*time.Hour), // the power went away
		"simple.service":    message(finished, 20*time.Hour),                                   // it only started
		"simplebad.service": message(finished, 21*time.Hour) + message(result, 20*time.Hour),
	})
	want := map[string]string{"good": "ok", "bad": "failed", "stopped": "unknown", "simple": "unknown", "simplebad": "failed"}
	for range 3 {
		jobs := jobsOf(t, root)
		for n, r := range want {
			if j := jobs[n+".service"]; j.Result != r {
				t.Errorf("%s: %+v, want %s", n, j, r)
			}
		}
		if j := jobs["bad.service"]; !near(j.Start, 21*time.Hour) || !near(j.End, 20*time.Hour) {
			t.Errorf("times: %+v", j)
		}
	}
	// The journal is on the disk, so each job is looked up one time.
	if n := len(lines(t, filepath.Join(dir, "read"))); n != len(names) {
		t.Errorf("the journal was read %d times", n)
	}
}

func TestJobNeverRan(t *testing.T) {
	root, _ := systemd(t, daily("new", "LastTriggerUSec=")+"\n"+daily("old"), service("new")+"\n"+service("old"), "[]", nil)
	jobs := jobsOf(t, root)
	if j := jobs["new.service"]; j.Result != "never" || !j.End.IsZero() {
		t.Errorf("%+v", j)
	}
	// The timer says that it ran, but the journal does not have it any more.
	if j := jobs["old.service"]; j.Result != "unknown" {
		t.Errorf("%+v", j)
	}
}

func TestJobRuns(t *testing.T) {
	root, _ := systemd(t, daily("a", "SubState=running")+"\n"+daily("b"),
		service("a", "ActiveState=activating", "SubState=start", "ExecMainStartTimestamp="+ago(time.Minute))+"\n"+
			service("b", "ActiveState=active", "SubState=exited", "ExecMainStartTimestamp="+ago(time.Hour), "ExecMainExitTimestamp="+ago(time.Minute)), "[]", nil)
	jobs := jobsOf(t, root)
	if j := jobs["a.service"]; j.Result != "running" || !near(j.Start, time.Minute) || !j.End.IsZero() {
		t.Errorf("%+v", j)
	}
	if j := jobs["b.service"]; j.Result != "ok" {
		t.Errorf("RemainAfterExit: %+v", j)
	}
}

// A timer can start a job that systemd then skips: a condition is not met, or
// another unit has a fault. systemd says "success", and the last good run stays.
func TestJobIsSkipped(t *testing.T) {
	// All fixtures share a single instant. A slow service lookup must not
	// move the reference we compare a recorded trigger against.
	reference := time.Now().UTC().Truncate(time.Second)
	stamp := func(d time.Duration) string { return reference.Add(-d).Format(clock) }
	ran := func(start, end time.Duration) []string {
		return []string{"ExecMainStartTimestamp=" + stamp(start), "ExecMainExitTimestamp=" + stamp(end)}
	}
	trigger := func(d time.Duration) string { return "LastTriggerUSec=" + stamp(d) }
	for _, c := range []struct {
		name      string
		timer     string
		service   []string
		journal   string
		skipped   time.Duration
		nothing   bool
		lastKnown string
	}{
		{"nine nights", trigger(14 * time.Hour), ran(9*24*time.Hour, 9*24*time.Hour-time.Hour), "", 14 * time.Hour, false, "ok"},
		{"since the server started", trigger(30 * time.Minute), nil, message(starting, 21*time.Hour) + message(finished, 20*time.Hour), 30 * time.Minute, false, "ok"},
		{"and the journal knows no run", trigger(30 * time.Minute), nil, "", 30 * time.Minute, false, "unknown"},
		{"it ran", trigger(2 * time.Hour), ran(2*time.Hour, time.Hour), "", 0, true, "ok"},
		{"it was quick", trigger(2 * time.Hour), ran(2*time.Hour, 2*time.Hour), "", 0, true, "ok"},
		{"somebody started it after that", trigger(14 * time.Hour), ran(2*time.Hour, time.Hour), "", 0, true, "ok"},
		{"the last run was so long that the timer came again", trigger(5 * time.Hour), ran(30*time.Hour, 2*time.Hour), "", 0, true, "ok"},
		{"the timer starts it now", trigger(20 * time.Second), ran(26*time.Hour, 25*time.Hour), "", 0, true, "ok"},
		{"before the server started, and the journal is empty", trigger(14 * time.Hour), nil, "", 0, true, "unknown"},
	} {
		root, _ := systemd(t, daily("a", c.timer), service("a", c.service...), "[]", map[string]string{"a.service": c.journal})
		if j := jobsOf(t, root)["a.service"]; j.Skipped.IsZero() != c.nothing || !c.nothing && !j.Skipped.Equal(reference.Add(-c.skipped)) || j.Result != c.lastKnown {
			t.Errorf("%s: %+v", c.name, j)
		}
	}
}

// Nobody can say that something did not run if it is not a service, or if its own
// script says that it ran.
func TestJobIsNotSkipped(t *testing.T) {
	root, _ := systemd(t, daily("a", "Unit=a.target", "LastTriggerUSec="+ago(30*time.Minute))+"\n"+daily("b", "LastTriggerUSec="+ago(30*time.Minute)),
		unit("a.target", "ActiveState=inactive", "SubState=dead", "Description=Many things")+"\n"+service("b", "ExecMainStartTimestamp="+ago(26*time.Hour), "ExecMainExitTimestamp="+ago(25*time.Hour)), "[]", nil)
	if j := jobsOf(t, root)["a.target"]; !j.Skipped.IsZero() || j.Name != "Many things" {
		t.Errorf("not a service: %+v", j)
	}
	if j := jobsOf(t, root)["b.service"]; j.Skipped.IsZero() {
		t.Errorf("%+v", j)
	}
	at := func(d time.Duration) string { return time.Now().Add(-d).Format(time.RFC3339) }
	put(t, root, "var/lib/knurlos-jobs/b.json", fmt.Sprintf(`{"start": %q, "end": %q, "ok": true, "unit": "b.service"}`, at(30*time.Minute), at(20*time.Minute)))
	if j := jobsOf(t, root)["b.service"]; !j.Skipped.IsZero() {
		t.Errorf("its script says that it ran: %+v", j)
	}
}

// The first command of a job can fail before its main program starts. Then only the
// state of the unit says it, and the old answer of the journal is not true any more.
func TestJobFailsBeforeItsProgram(t *testing.T) {
	root, dir := systemd(t, daily("a", "LastTriggerUSec="+ago(30*time.Hour)), service("a"), "[]", map[string]string{"a.service": message(starting, 30*time.Hour) + message(finished, 29*time.Hour)})
	if j := jobsOf(t, root)["a.service"]; j.Result != "ok" {
		t.Fatalf("%+v", j)
	}
	bad := []string{"ActiveState=failed", "SubState=failed", "Result=exit-code", "InactiveExitTimestamp=" + ago(2*time.Minute), "InactiveEnterTimestamp=" + ago(time.Minute)}
	put(t, dir, "timers", daily("a", "LastTriggerUSec="+ago(2*time.Minute)))
	put(t, dir, "services", service("a", bad...))
	if j := jobsOf(t, root)["a.service"]; j.Result != "failed" || !near(j.Start, 2*time.Minute) || !near(j.End, time.Minute) || !j.Skipped.IsZero() {
		t.Errorf("%+v", j)
	}
	// Its main program ran some days ago: these times are old.
	put(t, dir, "services", service("a", append(bad, "ExecMainStartTimestamp="+ago(50*time.Hour), "ExecMainExitTimestamp="+ago(49*time.Hour))...))
	if j := jobsOf(t, root)["a.service"]; j.Result != "failed" || !near(j.End, time.Minute) {
		t.Errorf("%+v", j)
	}
}

// Somebody starts the job by hand after a start of the server, or the next night
// comes: the journal has a new answer.
func TestJournalIsReadAgain(t *testing.T) {
	root, dir := systemd(t, daily("a", "LastTriggerUSec="+ago(30*time.Hour)), service("a"), "[]", map[string]string{"a.service": message(starting, 30*time.Hour) + message(finished, 29*time.Hour)})
	jobsOf(t, root)
	put(t, dir, "timers", daily("a", "LastTriggerUSec="+ago(3*time.Hour)))
	put(t, dir, "journal-a.service", message(starting, 3*time.Hour)+message(result, 2*time.Hour))
	if j := jobsOf(t, root)["a.service"]; j.Result != "failed" || !near(j.End, 2*time.Hour) {
		t.Errorf("%+v", j)
	}
}

// A timer with a mistake in its file does not run, so it must not leave the list.
func TestBrokenTimer(t *testing.T) {
	root, _ := systemd(t, strings.Join([]string{
		unit("bad.timer", "Unit=bad.service", "LoadState=bad-setting", "ActiveState=inactive", "UnitFileState=enabled"),
		daily("good"),
	}, "\n"), service("good"), "[]", nil)
	jobs := jobsOf(t, root)
	if j, ok := jobs["bad.timer"]; !ok || j.Result != "unreadable" || j.Name != "bad" || len(jobs) != 2 {
		t.Errorf("%+v", jobs)
	}
	root, _ = systemd(t, unit("bad.timer", "LoadState=error"), "", "[]", nil)
	if jobs = jobsOf(t, root); jobs["bad.timer"].Result != "unreadable" {
		t.Errorf("the only one: %+v", jobs)
	}
}

// One file can be the timer of many jobs: restic@.timer for restic@photos.timer.
func TestTimersFromOneFile(t *testing.T) {
	root, dir := systemd(t, daily("restic@photos"), service("restic@photos"), "[]", nil)
	units := filepath.Join(root, "etc/systemd/system")
	if err := os.Remove(filepath.Join(units, "restic@photos.timer")); err != nil {
		t.Fatal(err)
	}
	put(t, root, "etc/systemd/system/restic@.timer", "[Timer]\n")
	wants := filepath.Join(units, "timers.target.wants")
	if err := os.Mkdir(wants, 0o755); err != nil {
		t.Fatal(err)
	}
	for name, to := range map[string]string{
		"restic@photos.timer": "/etc/systemd/system/restic@.timer",
		"mine.timer":          "/etc/systemd/system/mine.timer",
		"e2scrub@x.timer":     "/usr/lib/systemd/system/e2scrub@.timer",
	} {
		if err := os.Symlink(to, filepath.Join(wants, name)); err != nil {
			t.Fatal(err)
		}
	}
	if j, ok := jobsOf(t, root)["restic@photos.service"]; !ok || j.Unit != "restic@photos.timer" || j.Result != "unknown" {
		t.Errorf("%+v", j)
	}
	if asked := lines(t, filepath.Join(dir, "asked"))[0]; strings.Count(asked, ".timer") != 1 {
		t.Errorf("asked %q", asked)
	}
}

func TestJobFile(t *testing.T) {
	at := func(d time.Duration) string { return time.Now().Add(-d).Format(time.RFC3339) }
	ran := []string{"ExecMainStartTimestamp=" + ago(2*time.Hour), "ExecMainExitTimestamp=" + ago(time.Hour)}
	root, _ := systemd(t, daily("a")+"\n"+daily("b")+"\n"+daily("c"), service("a", ran...)+"\n"+service("b", ran...)+"\n"+service("c", ran...), "[]", nil)
	file := func(name, text string) { put(t, root, "var/lib/knurlos-jobs/"+name, text) }
	file("a.json", fmt.Sprintf(`{"name": "Cloud backup", "start": %q, "end": %q, "ok": true, "files": 214, "bytes": 1840000000, "every": "24h", "unit": "a.service"}`, at(2*time.Hour), at(time.Hour)))
	file("b.json", fmt.Sprintf(`{"start": %q, "end": %q, "ok": false, "files": 3, "unit": "b.service"}`, at(2*time.Hour), at(time.Hour)))
	file("c.json", fmt.Sprintf(`{"start": %q, "end": %q, "ok": true, "files": 99, "unit": "c.service"}`, at(26*time.Hour), at(25*time.Hour)))
	file("own.json", fmt.Sprintf(`{"name": "Copy to a friend", "start": %q, "end": %q, "ok": false, "every": "7d"}`, at(3*time.Hour), at(2*time.Hour)))
	file("runs.json", fmt.Sprintf(`{"name": "Now", "start": %q}`, at(time.Minute)))
	file("broken.json", `{"name": `)
	file("future.json", fmt.Sprintf(`{"name": "From tomorrow", "start": %q, "end": %q, "ok": true}`, at(-24*time.Hour), at(-25*time.Hour)))
	file("nothing.json", `{}`)
	file("notes.txt", "not a job")
	if err := os.Symlink("/etc/passwd", filepath.Join(root, "var/lib/knurlos-jobs/link.json")); err != nil {
		t.Fatal(err)
	}

	jobs := jobsOf(t, root)
	if len(jobs) != 8 {
		t.Errorf("%d jobs: %+v", len(jobs), jobs)
	}
	if j := jobs["a.service"]; j.Name != "Cloud backup" || j.Files != 214 || j.Bytes != 1840000000 || j.Result != "ok" || j.Unit != "a.timer" {
		t.Errorf("with its timer: %+v", j)
	}
	if j := jobs["b.service"]; j.Name != "Job b" || j.Result != "failed" {
		t.Errorf("the script says no: %+v", j)
	}
	if j := jobs["c.service"]; j.Files != 0 || j.Result != "ok" {
		t.Errorf("the file is from an older run: %+v", j)
	}
	if j := jobs["own.json"]; j.Name != "Copy to a friend" || j.Result != "failed" || j.Every != (7*24*time.Hour).Milliseconds() || j.Timer != "" || !near(j.End, 2*time.Hour) {
		t.Errorf("%+v", j)
	}
	if j := jobs["runs.json"]; j.Result != "running" {
		t.Errorf("%+v", j)
	}
	for _, id := range []string{"broken.json", "future.json", "nothing.json"} {
		if j := jobs[id]; j.Result != "unreadable" || j.Name == "" || !j.End.IsZero() {
			t.Errorf("%s: %+v", id, j)
		}
	}
}

func TestTimers(t *testing.T) {
	root, _ := systemd(t, strings.Join([]string{
		daily("off", "ActiveState=inactive", "SubState=dead", "UnitFileState=disabled", "NextElapseUSecRealtime="),
		daily("stopped", "ActiveState=inactive", "SubState=dead", "NextElapseUSecRealtime="),
		daily("broken", "ActiveState=failed", "SubState=failed", "NextElapseUSecRealtime="),
		daily("start", "SubState=elapsed", "NextElapseUSecRealtime=", "TimersCalendar="),
		daily("hourly", "NextElapseUSecRealtime=", "NextElapseUSecMonotonic=1h 30min", "TimersCalendar=", "TimersMonotonic={ OnUnitActiveUSec=1h ; next_elapse=1h 30min }"),
		daily("weekly", "TimersCalendar={ OnCalendar=Mon *-*-* 00:00:00 ; next_elapse=x }"),
		daily("strange", "TimersCalendar={ OnCalendar=*-*-1,15 08:00:00 ; next_elapse=x }"),
	}, "\n"), strings.Join([]string{service("off"), service("stopped"), service("broken"), service("start"), service("hourly"), service("weekly"), service("strange", "Description=strange.service")}, "\n"), "[]", nil)
	jobs := jobsOf(t, root)
	for name, want := range map[string]string{"off": "off", "stopped": "stopped", "broken": "stopped", "start": "on", "hourly": "on"} {
		if j := jobs[name+".service"]; j.Timer != want {
			t.Errorf("%s: %+v, want %s", name, j, want)
		}
	}
	// The server started 1 hour ago, and the timer waits until 1 hour 30 after the start.
	if j := jobs["hourly.service"]; j.Every != time.Hour.Milliseconds() || !near(j.Next, -30*time.Minute) {
		t.Errorf("%+v", j)
	}
	if j := jobs["weekly.service"]; j.Every != (7 * 24 * time.Hour).Milliseconds() {
		t.Errorf("%+v", j)
	}
	if j := jobs["strange.service"]; j.Every != 0 || j.Name != "strange" {
		t.Errorf("%+v", j)
	}
}

func TestDebiansTimersAreHidden(t *testing.T) {
	root, dir := systemd(t, daily("mine"), service("mine"), "[]", nil)
	units := filepath.Join(root, "etc/systemd/system")
	put(t, root, "usr/lib/systemd/system/apt-daily.timer", "[Timer]\n")
	put(t, root, "home/me/linked.timer", "[Timer]\n")
	put(t, root, "etc/systemd/system/copy@.timer", "[Timer]\n")
	for name, to := range map[string]string{"apt-daily.timer": "/usr/lib/systemd/system/apt-daily.timer", "fstrim.timer": "/dev/null", "linked.timer": "/home/me/linked.timer"} {
		if err := os.Symlink(to, filepath.Join(units, name)); err != nil {
			t.Fatal(err)
		}
	}
	jobsOf(t, root)
	asked := lines(t, filepath.Join(dir, "asked"))[0]
	names := slices.DeleteFunc(strings.Fields(asked), func(w string) bool { return !strings.HasSuffix(w, ".timer") })
	if !slices.Equal(names, []string{"linked.timer", "mine.timer"}) {
		t.Errorf("asked %q", asked)
	}
}

func TestNoTimers(t *testing.T) {
	root, dir := systemd(t, daily("x"), "", `[{"unit": "smbd.service", "active": "failed"}]`, nil)
	if err := os.RemoveAll(filepath.Join(root, "etc")); err != nil {
		t.Fatal(err)
	}
	jobs, services := Jobs(context.Background(), root)
	if jobs.Values == nil || len(jobs.Values) != 0 || jobs.Problem != "" || !slices.Equal(services.Values, []string{"smbd"}) {
		t.Errorf("%+v %+v", jobs, services)
	}
	if n := len(lines(t, filepath.Join(dir, "asked"))); n != 1 {
		t.Errorf("systemctl ran %d times", n)
	}
}

func TestFailedServices(t *testing.T) {
	const list = `[{"unit": "a.service"}, {"unit": "smbd.service"}, {"unit": "smartmontools.service"}]`
	root, _ := systemd(t, daily("a"), service("a"), list, nil)
	_, services := Jobs(context.Background(), root)
	if !slices.Equal(services.Values, []string{"smbd", "smartmontools"}) { // a is a job
		t.Errorf("%+v", services)
	}
}

// smartd ends with a fault on a server without a disk that has health values. We
// brought this service, so its fault is not the fault of the owner.
func TestSmartdWithoutDisks(t *testing.T) {
	for _, c := range []struct {
		name   string
		health Part[map[string]Health]
		want   int
	}{
		{"no disk with values", Part[map[string]Health]{Values: map[string]Health{}}, 1},
		{"a disk with values", Part[map[string]Health]{Values: map[string]Health{"a": {}}}, 2},
		{"not known yet", Part[map[string]Health]{Problem: Reading}, 1},
	} {
		f := Facts{Health: c.health, Services: Part[[]string]{Values: []string{"smbd", "smartmontools"}}}
		kept := f.Services.Values
		f.HideOurs()
		if len(f.Services.Values) != c.want {
			t.Errorf("%s: %q", c.name, f.Services.Values)
		}
		// The helper keeps these values for the next question.
		if !slices.Equal(kept, []string{"smbd", "smartmontools"}) {
			t.Errorf("%s: the values that we keep are now %q", c.name, kept)
		}
	}
}

func TestSystemdDoesNotAnswer(t *testing.T) {
	root, _ := systemd(t, daily("a"), service("a"), "[]", nil)
	programs(t, map[string]string{"systemctl": "echo 'Failed to connect to bus' >&2; exit 1"})
	if jobs, services := Jobs(context.Background(), root); jobs.Problem != Unreadable || services.Problem != Unreadable {
		t.Errorf("%+v %+v", jobs, services)
	}
}

func TestJobLog(t *testing.T) {
	dir := programs(t, map[string]string{"journalctl": `echo "$*" >>read; printf '\033[1mThe backup starts\033[0m\nFatal: no key\n'`})
	got, err := JobLog(context.Background(), "backup.service")
	if err != nil || !slices.Equal(got, []string{"The backup starts", "Fatal: no key"}) {
		t.Errorf("%q %v", got, err)
	}
	if asked := lines(t, filepath.Join(dir, "read"))[0]; !strings.Contains(asked, "--unit=backup.service") || !strings.Contains(asked, "--lines=50") {
		t.Errorf("%q", asked)
	}
}
