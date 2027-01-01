// Package screens opens the panel in a real Chrome. The gate, the panel and the
// database are the real ones, in temporary folders.
package screens

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/emulation"
	"github.com/chromedp/cdproto/log"
	"github.com/chromedp/cdproto/runtime"
	"github.com/chromedp/chromedp"

	"github.com/tarikbc/KnurlOS/internal/address"
	"github.com/tarikbc/KnurlOS/internal/gate"
	"github.com/tarikbc/KnurlOS/internal/helper"
	"github.com/tarikbc/KnurlOS/internal/look"
	"github.com/tarikbc/KnurlOS/internal/panel"
	"github.com/tarikbc/KnurlOS/internal/people"
	"github.com/tarikbc/KnurlOS/web"
)

var chrome context.Context // one browser for all tests

func TestMain(m *testing.M) {
	options := append(chromedp.DefaultExecAllocatorOptions[:], chromedp.IgnoreCertErrors, chromedp.Flag("lang", "en-US"),
		chromedp.Flag("host-resolver-rules", names))
	if path := os.Getenv("CHROME"); path != "" {
		options = append(options, chromedp.ExecPath(path))
	}
	all, stop := chromedp.NewExecAllocator(context.Background(), options...)
	browser, end := chromedp.NewContext(all)
	if err := chromedp.Do(browser); err != nil {
		fmt.Fprintln(os.Stderr, "Chrome does not start:", err)
		os.Exit(1)
	}
	chrome = browser
	code := m.Run()
	end()
	stop()
	os.Exit(code)
}

// names is what the browser finds for the safe addresses of the tests. No test
// asks the internet.
const names = "MAP nas.example.net 127.0.0.1, MAP home.nas.example.net 127.0.0.1, MAP home.away.example.net 127.0.0.1, MAP *.example.net ~NOTFOUND"

// site is one server.
type site struct {
	t        *testing.T
	store    *people.Store
	url      string
	stopGate func()

	socket  string
	limit   *people.Limiter
	later   atomic.Int64 // seconds that the clock of the limiter is ahead
	updated atomic.Bool
	hang    atomic.Bool
	setups  atomic.Int64 // requests for a new owner
	looks   atomic.Int64 // questions about the server
	server  *http.Server
	facts   atomic.Pointer[look.Facts]
	lines   sync.Map     // the last lines, by "app:" or "job:" and the ID
	slow    atomic.Int64 // milliseconds that the helper needs

	address *safeAddress
	locks   diskFixture
	storage storageFixture
}

func newSite(t *testing.T) *site {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "knurlos") // the path of a socket must be short
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	s := &site{t: t, socket: filepath.Join(dir, "panel.sock"), limit: people.NewLimiter(), address: &safeAddress{}}
	s.with(aServer())
	s.limit.Now = func() time.Time { return time.Now().Add(time.Duration(s.later.Load()) * time.Second) }
	if s.store, err = people.Open(filepath.Join(dir, "panel.db")); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.store.Close() })
	// The panel and its server have one clock, or "today" depends on the day of the test.
	s.store.Now = func() time.Time { return clock }
	s.startPanel()

	// Another parallel test can get the same port between Close and Run.
	// Wait for this gate's own socket, not a TCP answer from the other test.
	for range 5 {
		l, err := net.Listen("tcp", ":0")
		if err != nil {
			t.Fatal(err)
		}
		port := l.Addr().(*net.TCPAddr).Port
		l.Close()
		err = s.startGate(dir, port)
		if errors.Is(err, syscall.EADDRINUSE) {
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		s.url = fmt.Sprintf("https://localhost:%d/", port)
		return s
	}
	t.Fatal("could not reserve a test port")
	return nil
}

func (s *site) startGate(dir string, port int) error {
	ctx, stop := context.WithCancel(context.Background())
	ended := make(chan error, 1)
	go func() {
		ended <- gate.Run(ctx, gate.Config{StateDir: dir, RunDir: dir, PanelSocket: s.socket, Port: port})
	}()
	for range 200 {
		select {
		case err := <-ended:
			stop()
			if err == nil {
				return errors.New("gate stopped during startup")
			}
			return err
		case <-time.After(10 * time.Millisecond):
		}
		if _, err := os.Stat(filepath.Join(dir, address.SocketName)); err == nil {
			s.stopGate = sync.OnceFunc(func() {
				stop()
				if err := <-ended; err != nil {
					s.t.Error("the gate:", err)
				}
			})
			s.t.Cleanup(s.stopGate)
			return nil
		}
	}
	stop()
	<-ended
	return errors.New("the gate does not start")
}

func (s *site) startPanel() {
	l, err := net.Listen("unix", s.socket)
	if err != nil {
		s.t.Fatal(err)
	}
	h := panel.Handler(s.store, s.limit, panel.Source{Look: s.look, Log: s.log, Address: s.address, Unlock: s.locks.status, Open: s.locks.open, Storage: s.storage.run}, web.Files())
	s.server = &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if s.hang.Load() {
			<-r.Context().Done()
			return
		}
		if r.URL.Path == "/" && s.updated.Load() {
			w.Header().Set("Content-Type", "text/html")
			fmt.Fprint(w, "<p>New version</p>")
			return
		}
		if r.URL.Path == "/api/setup" {
			s.setups.Add(1)
		}
		if r.URL.Path == "/api/server" {
			s.looks.Add(1)
		}
		h.ServeHTTP(w, r)
	})}
	go s.server.Serve(l)
	s.t.Cleanup(s.stopPanel)
}

func (s *site) stopPanel() { s.server.Close() }

// look gives the facts that the test wants, or no answer from the helper.
func (s *site) look(context.Context) (look.Facts, error) {
	time.Sleep(time.Duration(s.slow.Load()) * time.Millisecond)
	f := s.facts.Load()
	if f == nil {
		return look.Facts{}, errors.New("this server has no helper")
	}
	// The panel writes the names of the disks into its own copy, as with the real helper.
	b, err := json.Marshal(f)
	var own look.Facts
	return own, errors.Join(err, json.Unmarshal(b, &own))
}

func (s *site) log(_ context.Context, kind, id string) ([]string, error) {
	lines, ok := s.lines.Load(kind + ":" + id)
	if !ok {
		return nil, helper.ErrUnknown
	}
	return lines.([]string), nil
}

// with shows this server from now on.
func (s *site) with(f *look.Facts) *site {
	s.facts.Store(f)
	return s
}

// home gives a device where the owner is signed in.
func (s *site) home(steps ...step) *device {
	s.t.Helper()
	s.withOwner("Alex")
	d := s.device(steps...)
	d.signIn("Alex", "correct horse")
	return d
}

func (s *site) code() string {
	s.t.Helper()
	code, err := s.store.NewCode(s.t.Context())
	if err != nil {
		s.t.Fatal(err)
	}
	return code
}

func (s *site) withOwner(name string) *site {
	s.t.Helper()
	if _, err := s.store.CreateOwner(s.t.Context(), s.code(), name, "correct horse"); err != nil {
		s.t.Fatal(err)
	}
	return s
}

// device is one phone or computer, with its own cookies.
type device struct {
	context.Context
	t   *testing.T
	url string

	mu     sync.Mutex
	faults []string
}

// Ways to set up a device before it opens the panel.
var (
	inFront = command(emulation.SetFocusEmulationEnabled, emulation.SetFocusEmulationEnabledParams{Enabled: true})
	still   = command(emulation.SetEmulatedMedia, emulation.SetEmulatedMediaParams{
		Features: []*emulation.MediaFeature{{Name: "prefers-reduced-motion", Value: "reduce"}}})
)

func size(width, height int64) step {
	return command(emulation.SetDeviceMetricsOverride, emulation.SetDeviceMetricsOverrideParams{Width: width, Height: height, DeviceScaleFactor: 2})
}

func theme(name string) step {
	return command(emulation.SetEmulatedMedia, emulation.SetEmulatedMediaParams{
		Features: []*emulation.MediaFeature{{Name: "prefers-color-scheme", Value: name}}})
}

type step = chromedp.Action[chromedp.Void]

func command[P, R any](cmd cdp.Command[P, R], params P) step {
	return chromedp.Func(func(ctx context.Context, t *chromedp.Target) error {
		_, err := cdp.Call(ctx, t, cmd, params)
		return err
	})
}

func (s *site) device(steps ...step) *device {
	s.t.Helper()
	tab, end := chromedp.NewContext(chrome, chromedp.WithNewBrowserContext())
	s.t.Cleanup(end)
	d := &device{t: s.t, url: s.url}
	if err := chromedp.Listen(tab, d.listen); err != nil {
		s.t.Fatal(err)
	}
	var stop context.CancelFunc
	d.Context, stop = context.WithTimeout(tab, 100*time.Second)
	s.t.Cleanup(stop)
	s.t.Cleanup(func() {
		d.mu.Lock()
		defer d.mu.Unlock()
		if len(d.faults) > 0 {
			d.t.Errorf("faults in the console: %q", d.faults)
		}
	})
	d.do(inFront, size(390, 844)) // each device is in front of its own person
	d.do(steps...)
	d.do(chromedp.Navigate(s.url))
	return d
}

// listen keeps everything that the page writes to the console. A good page writes nothing.
func (d *device) listen(e any) {
	d.mu.Lock()
	defer d.mu.Unlock()
	switch e := e.(type) {
	case *runtime.EventExceptionThrown:
		text := e.ExceptionDetails.Text
		if e.ExceptionDetails.Exception != nil {
			text = e.ExceptionDetails.Exception.Description
		}
		d.faults = append(d.faults, text)
	case *runtime.EventConsoleAPICalled:
		d.faults = append(d.faults, fmt.Sprint(e.Type, " ", e.Args))
	case *log.EventEntryAdded:
		// The browser writes a line for each answer that is an error. We make those.
		if e.Entry.Source != log.EntrySourceNetwork {
			d.faults = append(d.faults, e.Entry.Text)
		}
	}
}

func (d *device) do(steps ...step) {
	d.t.Helper()
	ctx, stop := context.WithTimeout(d, 15*time.Second)
	defer stop()
	if err := chromedp.Do(ctx, steps...); err != nil {
		d.t.Fatalf("%v\nscreen: %s", err, d.text())
	}
}

// js runs code in the page. ask also gives the answer.
func (d *device) js(code string) {
	d.t.Helper()
	d.do(chromedp.Evaluate[chromedp.Void](code, chromedp.EvalAwaitPromise))
}

func ask[T any](d *device, code string) T {
	d.t.Helper()
	answer, err := chromedp.Run(d, chromedp.Evaluate[T](code, chromedp.EvalAwaitPromise))
	if err != nil {
		d.t.Fatalf("%v\nscreen: %s", err, d.text())
	}
	return answer
}

func (d *device) text() string {
	text, _ := chromedp.Run(d, chromedp.Evaluate[string]("document.body?.innerText || ''"))
	return strings.Join(strings.Fields(text), " ")
}

// see waits until all texts are on the screen.
func (d *device) see(texts ...string) {
	d.t.Helper()
	d.seeWithin(6*time.Second, texts...)
}

func (d *device) seeWithin(limit time.Duration, texts ...string) {
	d.t.Helper()
	var now string
	for end := time.Now().Add(limit); time.Now().Before(end); time.Sleep(25 * time.Millisecond) {
		now = d.text()
		missing := false
		for _, text := range texts {
			missing = missing || !strings.Contains(now, text)
		}
		if !missing {
			return
		}
	}
	d.t.Fatalf("%q is not on the screen: %s", texts, now)
}

func (d *device) notSee(text string) {
	d.t.Helper()
	if now := d.text(); strings.Contains(now, text) {
		d.t.Fatalf("%q is on the screen: %s", text, now)
	}
}

func field(label string) string {
	return fmt.Sprintf(`//input[@id=//label[normalize-space()=%q]/@for]`, label)
}

func button(text string) string { return fmt.Sprintf(`//button[normalize-space()=%q]`, text) }

// fill types into the field with this label, as a person does it.
func (d *device) fill(label, text string) {
	d.t.Helper()
	d.do(chromedp.Click(field(label)))
	d.js("document.activeElement.select()")
	d.do(chromedp.KeyEvent("\b"), chromedp.SendKeys(field(label), text))
}

func (d *device) tap(text string) {
	d.t.Helper()
	d.click(button(text))
}

// click waits until nothing moves. A person sees that too, and a tap on a key that
// still comes in goes beside it.
func (d *device) click(what string) {
	d.t.Helper()
	d.rests()
	d.do(chromedp.Click(what))
}

func (d *device) keys(all ...string) {
	d.t.Helper()
	for _, k := range all {
		d.do(chromedp.KeyEvent(k))
	}
}

// focus tells what has the focus: the text of a title or a button, or the label of a field.
func (d *device) focus() string {
	d.t.Helper()
	return ask[string](d, `(e => e.labels?.[0]?.innerText || e.innerText || e.tagName)(document.activeElement)`)
}

func (d *device) wantFocus(want string) {
	d.t.Helper()
	var got string
	for range 80 {
		if got = d.focus(); got == want {
			return
		}
		time.Sleep(25 * time.Millisecond)
	}
	d.t.Fatalf("the focus is on %q, want %q", got, want)
}
