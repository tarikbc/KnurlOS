package look

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Jobs reads the timers that the owner made, the files that own scripts write,
// and the services with a fault.
func Jobs(ctx context.Context, root string) (Part[[]Job], Part[[]string]) {
	now, s := time.Now(), source(root)
	jobs, err := timers(ctx, s, now)
	failed, err2 := failedServices(ctx, jobs)
	if err == nil {
		jobs = addFiles(s, jobs, now)
		slices.SortStableFunc(jobs, func(a, b Job) int {
			return cmp.Or(strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)), strings.Compare(a.ID, b.ID))
		})
	}
	return newPart(now, jobs, err), newPart(now, failed, errors.Join(err, err2))
}

/* ---------- systemd ---------- */

// show reads the answer of "systemctl show": one block for each unit.
func show(out []byte) map[string]map[string]string {
	units := map[string]map[string]string{}
	for block := range strings.SplitSeq(string(out), "\n\n") {
		u := map[string]string{}
		for line := range strings.Lines(block) {
			name, value, _ := strings.Cut(strings.TrimRight(line, "\n"), "=")
			u[name] = value
		}
		if u["Id"] != "" {
			units[u["Id"]] = u
		}
	}
	return units
}

// when reads a time of systemctl. We ask with the time zone UTC, because the short
// name of another zone does not say which one it is.
func when(text string) time.Time {
	t, err := time.Parse("Mon 2006-01-02 15:04:05 MST", text)
	if err != nil {
		return time.Time{}
	}
	return t
}

// ownTimers gives the timers whose file the owner made or linked.
func ownTimers(s source) []string {
	const dir = "etc/systemd/system"
	entries, _ := os.ReadDir(s.path(dir))
	var names, many []string // many: a file for more than one timer, "restic@"
	for _, e := range entries {
		if !strings.HasSuffix(e.Name(), ".timer") || e.IsDir() {
			continue
		}
		if e.Type()&os.ModeSymlink != 0 {
			to, err := os.Readlink(s.path(dir + "/" + e.Name()))
			if err != nil || to == "/dev/null" || strings.Contains(to, "/lib/systemd/") {
				continue // turned off for good, or a timer of Debian
			}
		}
		if one, ok := strings.CutSuffix(e.Name(), "@.timer"); ok {
			many = append(many, one+"@")
			continue
		}
		names = append(names, e.Name())
	}
	// "systemctl enable restic@photos.timer" makes a link with this name.
	links, _ := filepath.Glob(s.path(dir + "/*.wants/*@?*.timer"))
	for _, l := range links {
		name := filepath.Base(l)
		if slices.Contains(many, name[:strings.Index(name, "@")+1]) && !slices.Contains(names, name) {
			names = append(names, name)
		}
	}
	return names
}

func timers(ctx context.Context, s source, now time.Time) ([]Job, error) {
	jobs := []Job{}
	names := ownTimers(s)
	if len(names) == 0 {
		return jobs, nil
	}
	out, err := output(ctx, "systemctl", append([]string{"show", "--property=Id,Unit,LoadState,ActiveState,SubState,UnitFileState,NextElapseUSecRealtime,NextElapseUSecMonotonic,LastTriggerUSec,TimersCalendar,TimersMonotonic"}, names...)...)
	if err != nil {
		return nil, err
	}
	found := show(out)
	var services []string
	for _, name := range names {
		if t := found[name]; t["LoadState"] == "loaded" && t["Unit"] != "" {
			services = append(services, t["Unit"])
			continue
		}
		// systemd does not run a timer with a mistake in its file.
		jobs = append(jobs, Job{ID: name, Name: strings.TrimSuffix(name, ".timer"), Result: "unreadable"})
	}
	if len(services) == 0 {
		return jobs, nil
	}
	if out, err = output(ctx, "systemctl", append([]string{"show", "--property=Id,Type,Description,ActiveState,SubState,Result,ExecMainStartTimestamp,ExecMainExitTimestamp,InactiveExitTimestamp,InactiveEnterTimestamp"}, services...)...); err != nil {
		return nil, err
	}
	units := show(out)
	for _, name := range names {
		t := found[name]
		u, ok := units[t["Unit"]]
		if !ok {
			continue
		}
		job := Job{ID: t["Unit"], Unit: name, Name: cmp.Or(u["Description"], t["Unit"]), Timer: timerState(t), Next: next(s, t, now), Every: every(t).Milliseconds()}
		if job.Name == job.ID {
			job.Name = strings.TrimSuffix(job.ID, ".service")
		}
		if err := lastRun(ctx, s, &job, t, u); err != nil {
			return nil, err
		}
		job.Skipped = skipped(job, when(t["LastTriggerUSec"]), now, s.up())
		jobs = append(jobs, job)
	}
	return jobs, nil
}

func timerState(t map[string]string) string {
	switch {
	case t["ActiveState"] == "active":
		return "on"
	case strings.HasPrefix(t["UnitFileState"], "enabled"):
		return "stopped"
	default:
		return "off"
	}
}

func next(s source, t map[string]string, now time.Time) time.Time {
	if at := when(t["NextElapseUSecRealtime"]); !at.IsZero() {
		return at
	}
	after, ok := span(t["NextElapseUSecMonotonic"])
	up := s.up()
	if !ok || up == 0 {
		return time.Time{}
	}
	return now.Add(after - up).Truncate(time.Second)
}

// up is how long the server runs, 0 if nobody knows it.
func (s source) up() time.Duration {
	up, _ := strconv.ParseFloat(strings.Split(s.text("proc/uptime")+" ", " ")[0], 64)
	return time.Duration(up * float64(time.Second))
}

var (
	unitActive = regexp.MustCompile(`OnUnit(?:Active|Inactive)USec=([^;]+) ;`)
	calendar   = regexp.MustCompile(`OnCalendar=([^;]+) ;`)
	eachDay    = regexp.MustCompile(`^\*-\*-\* \d\d:\d\d:\d\d`)
	eachHour   = regexp.MustCompile(`^\*-\*-\* \*:\d\d:\d\d`)
	eachWeek   = regexp.MustCompile(`^[A-Z][a-z]{2} \*-\*-\* \d\d:\d\d:\d\d`)
)

// every gives the time between two runs for the usual timers, else 0.
func every(t map[string]string) time.Duration {
	if m := unitActive.FindStringSubmatch(t["TimersMonotonic"]); m != nil {
		d, _ := span(m[1])
		return d
	}
	m := calendar.FindAllStringSubmatch(t["TimersCalendar"], -1)
	if len(m) != 1 {
		return 0
	}
	switch at := m[0][1]; {
	case eachDay.MatchString(at):
		return 24 * time.Hour
	case eachHour.MatchString(at):
		return time.Hour
	case eachWeek.MatchString(at):
		return 7 * 24 * time.Hour
	}
	return 0
}

var parts = regexp.MustCompile(`([\d.]+) ?([a-z]+)`)

// span reads "1h 30min", "24h" or "7d".
func span(text string) (sum time.Duration, ok bool) {
	units := map[string]time.Duration{
		"us": time.Microsecond, "ms": time.Millisecond, "s": time.Second, "sec": time.Second, "m": time.Minute, "min": time.Minute,
		"h": time.Hour, "d": 24 * time.Hour, "day": 24 * time.Hour, "w": 7 * 24 * time.Hour, "week": 7 * 24 * time.Hour,
		"month": 2629800 * time.Second, "y": 31557600 * time.Second, "year": 31557600 * time.Second,
	}
	for _, p := range parts.FindAllStringSubmatch(text, -1) {
		n, err := strconv.ParseFloat(p[1], 64)
		unit, known := units[p[2]]
		if !known {
			unit, known = units[strings.TrimSuffix(p[2], "s")]
		}
		if err != nil || !known {
			return 0, false
		}
		sum, ok = sum+time.Duration(n*float64(unit)), true
	}
	return sum, ok
}

/* ---------- The last result ---------- */

func lastRun(ctx context.Context, s source, job *Job, t, u map[string]string) error {
	start, end := when(u["ExecMainStartTimestamp"]), when(u["ExecMainExitTimestamp"])
	works := slices.Contains([]string{"active", "activating", "deactivating"}, u["ActiveState"])
	if works && !slices.Contains([]string{"exited", "auto-restart", "dead"}, u["SubState"]) {
		job.Start, job.Result = start, "running"
		return nil
	}
	// Its first command can fail before the main program starts. So the times of the
	// main program are missing, or they are from another day.
	if from, to := when(u["InactiveExitTimestamp"]), when(u["InactiveEnterTimestamp"]); u["ActiveState"] == "failed" && to.After(end) {
		job.Start, job.End, job.Result = from, to, "failed"
		return nil
	}
	if !end.IsZero() {
		job.Start, job.End, job.Result = start, end, "ok"
		if u["Result"] != "success" || u["ActiveState"] == "failed" {
			job.Result = "failed"
		}
		return nil
	}
	// It did not run since the server started. systemd then says "success" for
	// all of them, so only the journal knows.
	r, err := fromJournal(ctx, s, job.ID, t["LastTriggerUSec"], u["Type"] == "oneshot")
	if err != nil {
		return err
	}
	job.Start, job.End, job.Result = r.start, r.end, r.result
	if r.result == "" {
		job.Result = "never"
		if t["LastTriggerUSec"] != "" && t["LastTriggerUSec"] != "n/a" {
			job.Result = "unknown"
		}
	}
	return nil
}

// skipped gives the time when the timer started the job, if nothing ran then:
// systemd can skip it, for example because a folder is not there, and calls this a
// success.
func skipped(job Job, trigger, now time.Time, up time.Duration) time.Time {
	last := job.End
	if last.IsZero() {
		last = job.Start
	}
	switch {
	case !strings.HasSuffix(job.ID, ".service"):
		return time.Time{} // nobody says when it ran
	case job.Result == "running", trigger.IsZero(), now.Sub(trigger) < time.Minute:
		return time.Time{} // it can still start
	case last.IsZero() && trigger.Before(now.Add(-up)):
		return time.Time{} // the journal does not have it any more
	case trigger.Sub(last) < time.Minute:
		return time.Time{}
	}
	return trigger
}

type oldRun struct {
	trigger    string // the answer is true until the timer comes again
	start, end time.Time
	result     string
}

// What systemd writes to the journal: man systemd.journal-fields, sd-messages.h.
const (
	saysStarting = "7d4958e842da4a758f6c1cdc7b36dcc5"
	saysStarted  = "39f53479d3a045ac8e11786248231fbf" // for a oneshot: finished
	saysFailed   = "be02cf6855d2428ba40df7e9d022f03d"
	saysResult   = "d9b373ed55a64feb8242e02dbe79a49c" // it ended with a fault
	saysGood     = "7ad2d189f7e94e70a38c781354912448" // it ended without one
)

// The journal is on the disk. Before a new run its answer stays the same, so each
// job is looked up one time.
var journal sync.Map // of oldRun, by the root and the service

func fromJournal(ctx context.Context, s source, service, trigger string, oneshot bool) (oldRun, error) {
	key := string(s) + "\n" + service
	if known, ok := journal.Load(key); ok && known.(oldRun).trigger == trigger {
		return known.(oldRun), nil
	}
	args := []string{"--output=json", "--output-fields=MESSAGE_ID", "--quiet", "--no-pager", "--lines=8", "_PID=1", "UNIT=" + service}
	for _, id := range []string{saysStarting, saysStarted, saysFailed, saysResult, saysGood} {
		args = append(args, "MESSAGE_ID="+id)
	}
	out, err := output(ctx, "journalctl", args...)
	if err != nil {
		return oldRun{}, err
	}
	var r oldRun
	for line := range strings.Lines(string(out)) {
		var m struct {
			ID string `json:"MESSAGE_ID"`
			At string `json:"__REALTIME_TIMESTAMP"`
		}
		if json.Unmarshal([]byte(line), &m) != nil {
			continue
		}
		micro, _ := strconv.ParseInt(m.At, 10, 64)
		at := time.UnixMicro(micro).UTC()
		switch {
		case m.ID == saysStarting:
			r = oldRun{start: at, result: "unknown"} // until there is an end
		case m.ID == saysStarted && !oneshot:
			r = oldRun{start: at, result: "unknown"}
		case m.ID == saysStarted, m.ID == saysGood && r.result != "failed":
			r.end, r.result = at, "ok"
		case m.ID == saysFailed, m.ID == saysResult:
			r.end, r.result = at, "failed"
		}
	}
	r.trigger = trigger
	journal.Store(key, r)
	return r, nil
}

/* ---------- The files of own scripts ---------- */

const jobFiles = "var/lib/knurlos-jobs"

// jobFile is what a script of the owner writes after its run.
type jobFile struct {
	Name  string    `json:"name"`
	Start time.Time `json:"start"`
	End   time.Time `json:"end"`
	OK    *bool     `json:"ok"`
	Files uint64    `json:"files"`
	Bytes uint64    `json:"bytes"`
	Every string    `json:"every"`
	Unit  string    `json:"unit"`
}

func addFiles(s source, jobs []Job, now time.Time) []Job {
	entries, _ := os.ReadDir(s.path(jobFiles))
	for _, e := range entries {
		if !e.Type().IsRegular() || filepath.Ext(e.Name()) != ".json" {
			continue
		}
		file, result := readJobFile(s.path(jobFiles+"/"+e.Name()), now)
		interval, _ := span(file.Every)
		if i := slices.IndexFunc(jobs, func(j Job) bool { return file.Unit != "" && (j.ID == file.Unit || j.Unit == file.Unit) }); i >= 0 {
			merge(&jobs[i], file, result, interval)
			continue
		}
		jobs = append(jobs, Job{
			ID: e.Name(), Name: cmp.Or(file.Name, strings.TrimSuffix(e.Name(), ".json")), Start: file.Start, End: file.End,
			Result: result, Every: interval.Milliseconds(), Files: file.Files, Bytes: file.Bytes,
		})
	}
	return jobs
}

func readJobFile(path string, now time.Time) (file jobFile, result string) {
	info, err := os.Lstat(path)
	if err != nil || info.Size() > 64<<10 {
		return jobFile{}, "unreadable"
	}
	text, err := os.ReadFile(path)
	if err != nil || json.Unmarshal(text, &file) != nil {
		return jobFile{}, "unreadable"
	}
	if letters := []rune(file.Name); len(letters) > 100 {
		file.Name = string(letters[:100])
	}
	soon := now.Add(5 * time.Minute) // the clock of another computer can be a little wrong
	switch {
	case file.Start.After(soon), file.End.After(soon), file.Start.IsZero() && file.End.IsZero(), !file.End.IsZero() && (file.OK == nil || file.End.Before(file.Start)):
		return jobFile{Name: file.Name, Unit: file.Unit}, "unreadable"
	case file.End.IsZero():
		return file, "running"
	case *file.OK:
		return file, "ok"
	default:
		return file, "failed"
	}
}

// merge adds what the script says to its timer. The numbers of an older run would
// be wrong beside the times of this one.
func merge(job *Job, file jobFile, result string, interval time.Duration) {
	job.Name = cmp.Or(file.Name, job.Name)
	job.Every = cmp.Or(interval.Milliseconds(), job.Every)
	if job.Result == "running" || file.End.IsZero() || file.End.Before(job.Start.Add(-time.Minute)) {
		return
	}
	job.Files, job.Bytes = file.Files, file.Bytes
	if file.End.After(job.Skipped) {
		job.Skipped = time.Time{}
	}
	if job.Result == "unknown" || job.Result == "never" {
		job.Start, job.End, job.Result = file.Start, file.End, result
	}
	if result == "failed" {
		job.Result = "failed"
	}
}

/* ---------- Services and lines ---------- */

func failedServices(ctx context.Context, jobs []Job) ([]string, error) {
	out, err := output(ctx, "systemctl", "list-units", "--failed", "--type=service", "--output=json", "--no-pager")
	if err != nil {
		return nil, err
	}
	var units []struct {
		Unit string `json:"unit"`
	}
	if err := json.Unmarshal(out, &units); err != nil {
		return nil, err
	}
	names := []string{}
	for _, u := range units {
		if !slices.ContainsFunc(jobs, func(j Job) bool { return j.ID == u.Unit }) {
			names = append(names, strings.TrimSuffix(u.Unit, ".service"))
		}
	}
	return names, nil
}

// JobLog gives the last 50 lines of a job. They can have secrets, see Log.
func JobLog(ctx context.Context, service string) ([]string, error) {
	out, err := output(ctx, "journalctl", "--unit="+service, "--output=cat", "--quiet", "--no-pager", "--lines="+strconv.Itoa(logLines))
	return tidy(string(out)), err
}
