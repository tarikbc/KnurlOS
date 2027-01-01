package helper

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/tarikbc/KnurlOS/internal/judge"
	"github.com/tarikbc/KnurlOS/internal/look"
)

func part[T any](values T) look.Part[T] { return look.Part[T]{At: time.Now(), Values: values} }

// server has one of everything. A test changes what it needs.
func server() readers {
	return readers{
		disks: func(context.Context) (look.Part[[]look.Storage], look.Part[[]look.Disk]) {
			return part([]look.Storage{{ID: "s"}}), part([]look.Disk{{ID: "a", Device: "sda"}})
		},
		health: func(_ context.Context, disks []look.Disk) look.Part[map[string]look.Health] {
			return part(map[string]look.Health{disks[0].ID: {Temp: 36}})
		},
		memory:   func() look.Part[look.Memory] { return part(look.Memory{Total: 8}) },
		machines: func() look.Part[[]look.Machine] { return part([]look.Machine{{Name: "test"}}) },
		apps: func(context.Context) look.Part[[]look.App] {
			return part([]look.App{{ID: "photos", Speaker: "photos-server"}})
		},
		jobs: func(context.Context) (look.Part[[]look.Job], look.Part[[]string]) {
			return part([]look.Job{{ID: "backup.service", Unit: "backup.timer"}, {ID: "own.json"}}), part([]string{"smbd"})
		},
		appLog: func(context.Context, string) ([]string, error) { return []string{"a line"}, nil },
		jobLog: func(context.Context, string) ([]string, error) { return []string{"a line"}, nil },
	}
}

// start runs the helper and gives its socket and the end of Run.
func start(t *testing.T, r readers, allow uint32, idle time.Duration) (socket string, ended chan error) {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "help") // the path of a socket must be short
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	socket = filepath.Join(dir, "h.sock")
	l, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	ctx, stop := context.WithCancel(context.Background())
	ended = make(chan error, 1)
	go func() { ended <- run(ctx, l, allow, idle, newHelper(r)) }()
	t.Cleanup(stop)
	return socket, ended
}

func me() uint32 { return uint32(os.Getuid()) }

func call(t *testing.T, socket, method, path string) (status int, text string, err error) {
	t.Helper()
	c := http.Client{Timeout: 10 * time.Second, Transport: &http.Transport{DisableKeepAlives: true, DialContext: func(context.Context, string, string) (net.Conn, error) {
		return net.Dial("unix", socket)
	}}}
	r, err := http.NewRequest(method, "http://helper", nil)
	if err != nil {
		t.Fatal(err)
	}
	r.URL.Opaque = path // as it is, also with ".."
	a, err := c.Do(r)
	if err != nil {
		return 0, "", err
	}
	defer a.Body.Close()
	b, err := io.ReadAll(a.Body)
	return a.StatusCode, string(b), err
}

func TestLook(t *testing.T) {
	socket, _ := start(t, server(), me(), time.Minute)
	f, err := Ask(context.Background(), socket)
	if err != nil {
		t.Fatal(err)
	}
	host, _ := os.Hostname()
	if f.Host != host || len(f.Storages.Values) != 1 || len(f.Disks.Values) != 1 || f.Health.Values["a"].Temp != 36 || f.Memory.Values.Total != 8 ||
		len(f.Apps.Values) != 1 || len(f.Machines.Values) != 1 || len(f.Jobs.Values) != 2 || len(f.Services.Values) != 1 {
		t.Errorf("%+v", f)
	}
	if time.Since(f.Memory.At) > time.Minute {
		t.Errorf("the time is lost: %v", f.Memory.At)
	}
}

func TestOnlyThePanelMayAsk(t *testing.T) {
	if me() == 0 {
		t.Skip("root may always ask")
	}
	r := server()
	var asked atomic.Int32
	r.memory = func() look.Part[look.Memory] { asked.Add(1); return part(look.Memory{}) }
	socket, _ := start(t, r, me()+1, time.Minute)
	if status, text, err := call(t, socket, "GET", "/look"); err == nil {
		t.Errorf("an answer: %d %s", status, text)
	}
	if asked.Load() != 0 {
		t.Error("the helper looked")
	}
}

func TestUnknownAction(t *testing.T) {
	socket, _ := start(t, server(), me(), time.Minute)
	for _, c := range []struct {
		method, path string
		want         int
	}{
		{"POST", "/look", 405}, {"DELETE", "/log?app=photos", 405}, {"GET", "/run", 404}, {"GET", "/", 404},
		{"GET", "/look/../x", 404}, {"GET", "/look/", 404}, {"GET", "//look", 404},
	} {
		if status, text, err := call(t, socket, c.method, c.path); err != nil || status != c.want {
			t.Errorf("%s %s: %d %s %v, want %d", c.method, c.path, status, text, err, c.want)
		}
	}
}

func TestLog(t *testing.T) {
	r := server()
	var asked []string
	keep := func(kind string) func(context.Context, string) ([]string, error) {
		return func(_ context.Context, id string) ([]string, error) {
			asked = append(asked, kind+" "+id)
			return []string{"one", "two"}, nil
		}
	}
	r.appLog, r.jobLog = keep("app"), keep("job")
	socket, _ := start(t, r, me(), time.Minute)
	for _, c := range []struct{ kind, id, want string }{{"app", "photos", "app photos-server"}, {"job", "backup.service", "job backup.service"}} {
		asked = nil
		lines, err := AskLog(context.Background(), socket, c.kind, c.id)
		if err != nil || strings.Join(lines, ",") != "one,two" || strings.Join(asked, ",") != c.want {
			t.Errorf("%v: %q %v, asked %q", c, lines, err, asked)
		}
	}
}

func TestLogOfUnknownContainer(t *testing.T) {
	r := server()
	never := func(_ context.Context, id string) ([]string, error) {
		t.Errorf("asked for %q", id)
		return nil, nil
	}
	r.appLog, r.jobLog = never, never
	socket, _ := start(t, r, me(), time.Minute)
	for _, c := range [][2]string{
		{"app", "other"}, {"app", ""}, {"app", "photos-server"}, {"app", "../photos"}, {"job", "ssh.service"}, {"job", "backup.timer"},
		{"job", "own.json"}, // a file of a script has no lines in the journal
		{"job", "--since=today"}, {"service", "smbd"},
	} {
		if lines, err := AskLog(context.Background(), socket, c[0], c[1]); !errors.Is(err, ErrUnknown) {
			t.Errorf("%q: %q %v", c, lines, err)
		}
	}
}

// Nothing that hangs may hold the rest.
func TestSlowGroup(t *testing.T) {
	t.Parallel()
	r, hang := server(), make(chan struct{})
	defer close(hang)
	var health atomic.Int32
	r.jobs = func(context.Context) (look.Part[[]look.Job], look.Part[[]string]) {
		<-hang // also after its time is over
		return look.Part[[]look.Job]{}, look.Part[[]string]{}
	}
	r.health = func(ctx context.Context, _ []look.Disk) look.Part[map[string]look.Health] {
		health.Add(1)
		if end, ok := ctx.Deadline(); !ok || time.Until(end) < 8*time.Second {
			t.Errorf("the disks have only until %v", end)
		}
		<-hang
		return look.Part[map[string]look.Health]{}
	}
	socket, _ := start(t, r, me(), time.Minute)
	begin := time.Now()
	f, err := Ask(context.Background(), socket)
	if took := time.Since(begin); err != nil || took > 4500*time.Millisecond {
		t.Fatalf("%v after %v", err, took)
	}
	if f.Jobs.Problem != look.Timeout || f.Services.Problem != look.Timeout || f.Health.Problem != look.Reading {
		t.Errorf("jobs %q, services %q, health %q", f.Jobs.Problem, f.Services.Problem, f.Health.Problem)
	}
	if f.Disks.Problem+f.Memory.Problem+f.Apps.Problem != "" || len(f.Disks.Values) != 1 || len(f.Apps.Values) != 1 {
		t.Errorf("the others: %+v", f)
	}
	if f.Jobs.At.IsZero() || f.Health.At.IsZero() {
		t.Error("a group without a time")
	}
	if n := health.Load(); n != 1 {
		t.Errorf("health was read %d times", n)
	}
}

func TestCell(t *testing.T) {
	t.Parallel()
	var c cell[int]
	c.keep, c.limit = 100*time.Millisecond, 200*time.Millisecond
	var reads atomic.Int32
	hang := make(chan struct{})
	good := func(context.Context) (int, bool) { return int(reads.Add(1)), true }
	bad := func(context.Context) (int, bool) { reads.Add(1); <-hang; return 99, true }
	get := func(read func(context.Context) (int, bool)) (int, state) {
		ctx, stop := context.WithTimeout(context.Background(), 50*time.Millisecond)
		defer stop()
		return c.get(ctx, read)
	}
	if v, s := get(bad); v != 0 || s != first {
		t.Errorf("the first look: %d %v", v, s)
	}
	time.Sleep(200 * time.Millisecond)
	if v, s := get(good); v != 0 || s != late {
		t.Errorf("it hangs: %d %v", v, s)
	}
	if n := reads.Load(); n != 1 {
		t.Errorf("%d readers behind one that hangs", n)
	}
	close(hang)
	time.Sleep(20 * time.Millisecond)
	if v, s := get(good); v != 99 || s != ready {
		t.Errorf("it came back: %d %v", v, s)
	}
	time.Sleep(110 * time.Millisecond)
	if v, s := get(good); v != 2 || s != ready {
		t.Errorf("a new one: %d %v", v, s)
	}

	// What we knew stays until the new look is late.
	time.Sleep(110 * time.Millisecond)
	hang = make(chan struct{})
	defer close(hang)
	if v, s := get(bad); v != 2 || s != ready {
		t.Errorf("the old value: %d %v", v, s)
	}
	time.Sleep(200 * time.Millisecond)
	if v, s := get(bad); v != 2 || s != late {
		t.Errorf("the old value of a reader that hangs: %d %v", v, s)
	}
}

func TestManyPhones(t *testing.T) {
	r := server()
	var disks, health, apps, jobs atomic.Int32
	slow := func(n *atomic.Int32) { n.Add(1); time.Sleep(100 * time.Millisecond) }
	s := server()
	r.disks = func(ctx context.Context) (look.Part[[]look.Storage], look.Part[[]look.Disk]) {
		slow(&disks)
		return s.disks(ctx)
	}
	r.health = func(ctx context.Context, d []look.Disk) look.Part[map[string]look.Health] {
		slow(&health)
		return s.health(ctx, d)
	}
	r.apps = func(ctx context.Context) look.Part[[]look.App] { slow(&apps); return s.apps(ctx) }
	r.jobs = func(ctx context.Context) (look.Part[[]look.Job], look.Part[[]string]) {
		slow(&jobs)
		return s.jobs(ctx)
	}
	socket, _ := start(t, r, me(), time.Minute)
	var all sync.WaitGroup
	for range 50 {
		all.Go(func() {
			if f, err := Ask(context.Background(), socket); err != nil || f.Health.Values["a"].Temp != 36 {
				t.Errorf("%+v %v", f, err)
			}
		})
	}
	all.Wait()
	for name, n := range map[string]*atomic.Int32{"disks": &disks, "health": &health, "apps": &apps, "jobs": &jobs} {
		if n.Load() != 1 {
			t.Errorf("%s: %d times", name, n.Load())
		}
	}
}

func TestEndsWhenIdle(t *testing.T) {
	t.Parallel()
	r := server()
	r.memory = func() look.Part[look.Memory] { time.Sleep(500 * time.Millisecond); return part(look.Memory{Total: 8}) }
	socket, ended := start(t, r, me(), 200*time.Millisecond)
	time.Sleep(150 * time.Millisecond) // in the last moment, and it needs longer than the limit
	if f, err := Ask(context.Background(), socket); err != nil || f.Memory.Values.Total != 8 {
		t.Errorf("the last question: %+v %v", f, err)
	}
	select {
	case <-ended:
		t.Error("it ended before the answer")
	default:
	}
	select {
	case err := <-ended:
		if err != nil {
			t.Error(err)
		}
	case <-time.After(2 * time.Second):
		t.Error("it does not end")
	}
}

// A disk can hold a program for hours, and nothing ends it. systemd cannot end the
// helper then either, and the panel would get no answer at all.
func TestStaysWhileAProgramHangs(t *testing.T) {
	t.Parallel()
	r := server()
	var hangs atomic.Bool
	hangs.Store(true)
	r.hangs = hangs.Load
	socket, ended := start(t, r, me(), 100*time.Millisecond)
	select {
	case <-ended:
		t.Fatal("it ended, and its program did not")
	case <-time.After(600 * time.Millisecond):
	}
	if _, err := Ask(context.Background(), socket); err != nil {
		t.Error(err)
	}
	hangs.Store(false)
	select {
	case <-ended:
	case <-time.After(2 * time.Second):
		t.Error("the program ended, and the helper did not")
	}
}

// Each one waits a little longer than the one that it asks. Else the page says that
// the server does not answer, and the panel knew why.
func TestLimitsFit(t *testing.T) {
	number := func(file, form string) time.Duration {
		text, err := os.ReadFile(filepath.Join("../..", file))
		if err != nil {
			t.Fatal(err)
		}
		m := regexp.MustCompile(form).FindSubmatch(text)
		if m == nil {
			t.Fatalf("%s has no %s", file, form)
		}
		n, _ := strconv.ParseFloat(string(m[1]), 64)
		return time.Duration(n * float64(time.Second))
	}
	page := number("web/src/live.js", `oneTry = (\d+)e3`)
	if askTime < 2*waitTime+time.Second || askTime > page-time.Second {
		t.Errorf("the helper needs up to %v, the panel waits %v, the page waits %v", 2*waitTime, askTime, page)
	}
	if stop := number("packaging/systemd/knurlos-helper.service", `(?m)^TimeoutStopSec=(\d+)$`); stop < waitTime+time.Second || stop > 10*time.Second {
		t.Errorf("systemd waits %v for the end", stop)
	}
}

func TestEndsWhenSystemdStopsIt(t *testing.T) {
	dir, err := os.MkdirTemp("/tmp", "help")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	l, err := net.Listen("unix", filepath.Join(dir, "h.sock"))
	if err != nil {
		t.Fatal(err)
	}
	ctx, stop := context.WithCancel(context.Background())
	stop()
	if err := run(ctx, l, me(), time.Minute, newHelper(server())); err != nil {
		t.Error(err)
	}
}

func TestNothingSecretInTheLog(t *testing.T) {
	var journal bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&journal, nil)))
	defer slog.SetDefault(old)
	r := server()
	r.appLog = func(context.Context, string) ([]string, error) { return []string{"token=hunter2"}, nil }
	r.jobLog = func(context.Context, string) ([]string, error) {
		return []string{"token=hunter2"}, errors.New("the end is missing")
	}
	socket, _ := start(t, r, me(), time.Minute)
	if _, err := Ask(context.Background(), socket); err != nil {
		t.Fatal(err)
	}
	if journal.Len() != 0 {
		t.Errorf("a look writes to the journal:\n%s", journal.String())
	}
	if _, err := AskLog(context.Background(), socket, "app", "photos"); err != nil {
		t.Fatal(err)
	}
	if _, err := AskLog(context.Background(), socket, "job", "backup.service"); err == nil || errors.Is(err, ErrUnknown) {
		t.Errorf("a log that cannot be read: %v", err)
	}
	if text := journal.String(); strings.Contains(text, "hunter2") || !strings.Contains(text, "photos") {
		t.Errorf("the journal:\n%s", text)
	}
}

func TestNoHelper(t *testing.T) {
	if _, err := Ask(context.Background(), "/tmp/there-is-no-helper.sock"); err == nil {
		t.Error("no error")
	}
}

// One disk that hangs makes each look at the health as long as it can be. The
// health of the other disks must not get too old because of it.
func TestHealthWithADiskThatHangs(t *testing.T) {
	if oldest := healthTime + healthKeeps + healthTime; oldest >= judge.FreshHealth {
		t.Errorf("the health can be %s old, and after %s the panel says that it sees no disk", oldest, judge.FreshHealth)
	}
}
