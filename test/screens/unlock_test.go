package screens

import (
	"context"
	"database/sql"
	"fmt"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/chromedp/chromedp"
	"github.com/chromedp/chromedp/kb"

	"github.com/tarikbc/KnurlOS/internal/look"
	"github.com/tarikbc/KnurlOS/internal/unlock"
)

// The account editor comes later. Supply a family account with the same test password.
func familyDevice(t *testing.T) *device {
	t.Helper()
	s := newSite(t).withOwner("Alex")
	db, err := sql.Open("sqlite", filepath.Join(filepath.Dir(s.socket), "panel.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec("INSERT INTO person (name, name_key, role, password, created) SELECT 'Sam', 'sam', 'family', password, 0 FROM person"); err != nil {
		t.Fatal(err)
	}
	d := s.device(still)
	d.signIn("Sam", "correct horse")
	return d
}
func TestUnlockFamily(t *testing.T) {
	t.Parallel()
	d := familyDevice(t)
	d.see("The owner must open the disks")
	for _, hide := range []string{"Server", "Disk 1", "Disk passphrase", "photos.service"} {
		d.notSee(hide)
	}
	d.tap("Sign out")
	d.see("I forgot the password")
}

// The panel and its sessions are real. Only the privileged disk helper is
// replaced here. The VM tests cover the real block devices.
type diskFixture struct {
	current  atomic.Pointer[unlock.Plan]
	requests atomic.Int32
	key      atomic.Value
	degraded atomic.Bool
}

func (f *diskFixture) status(context.Context) (unlock.Plan, error) {
	if p := f.current.Load(); p != nil {
		return *p, nil
	}
	return unlock.Plan{State: "off"}, nil
}
func (f *diskFixture) open(_ context.Context, revision string, secret []byte, degraded bool) (unlock.Progress, error) {
	p := f.current.Load()
	if p == nil || p.Revision != revision {
		return unlock.Progress{}, unlock.ErrStale
	}
	f.requests.Add(1)
	f.key.Store(string(secret))
	f.degraded.Store(degraded)
	if p.State == "resume" {
		f.change("mount")
	} else {
		f.change("opening")
	}
	return *f.current.Load().Operation, nil
}
func (f *diskFixture) change(view string) {
	p := unlock.Plan{
		State: "closed", Revision: strings.Repeat("a", 64), Recovery: "groups",
		Boot:    look.Boot{Cause: "unknown", Start: clock.Add(-4 * time.Minute)},
		Members: []unlock.Member{{Number: 1, Label: "1T4P", State: "closed"}, {Number: 2, Label: "9PX4", State: "closed"}},
		Waiting: []string{"photos.service", "files.service"},
	}
	op := &unlock.Progress{ID: "job", Revision: p.Revision, Member: 2}
	switch view {
	case "wrong":
		p.Operation = op
		p.Revision = strings.Repeat("b", 64)
		op.State, op.Problem = "failed", "wrong_secret"
	case "replaced":
		p.Members[1].Label = "1X7T"
		p.Revision = strings.Repeat("c", 64)
	case "unknown":
		p = unlock.Plan{State: "unknown"}
	case "text":
		p.Recovery = "text"
	case "missing", "alone", "unsafe", "partial":
		p.Members[1].State = "missing"
		p.State, p.Missing, p.Degraded = "missing", 1, view != "unsafe"
		if view == "partial" {
			p.Members[0].State = "open"
			p.State, p.Mounted, p.ReadOnly = "partial", true, true
		}
	case "four":
		for i := 3; i <= 4; i++ {
			p.Members = append(p.Members, unlock.Member{Number: i, Label: "4A6B", State: "closed"})
		}
	case "opening", "mount", "done", "stalled", "mixed", "resumeMount", "resumeStart":
		p.Operation = op
		p.State, op.State = "opening", "opening"
		p.Members[0].State = "open"
		if view != "opening" {
			p.State, op.State = "mounting", "mounting"
			p.Members[1].State = "open"
			op.Member = 0
		}
		if view == "resumeMount" || view == "resumeStart" {
			p.Revision = strings.Repeat("d", 64)
			p.State, p.Mounted = "resume", view == "resumeStart"
			op.State, op.Problem = "failed", "interrupted"
		}
		if view == "mixed" {
			p.State, p.Mounted, op.State = "open", true, "failed"
			p.Failed, p.Waiting = []string{"photos.service"}, []string{"files.service"}
			op.Problem = "service_failed"
		}
		if view == "done" || view == "stalled" {
			p.State, p.Mounted, op.State, p.Waiting = "open", true, "done", nil
			if view == "stalled" {
				p.Failed = []string{"photos.service"}
				op.State, op.Problem = "failed", "service_failed"
			}
		}
	}
	f.current.Store(&p)
}

func TestUnlockScreens(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	s.locks.change("locked")
	d := s.home(still)
	d.see("The disks are locked", "The cause is unknown", "1T4P", "9PX4", "photos.service", "Disk passphrase")
	d.wantFocus("The disks are locked")
	d.notSee(allGood)
	d.notSee("Turn it on")
	d.keys(kb.Tab)
	d.wantFocus("Disk passphrase")
	d.js(`window.originalInput = document.activeElement; originalInput.value = " e\u0301xample  "; window.hits=0;
 const post=window.fetch;window.fetch=async(url,opts)=>{
 if(url=="/api/unlock" && opts.method=="POST"){ window.hits++;await new Promise(r=>window.resume=r) }
 return post(url,opts)}`)
	d.keys(kb.Enter)
	d.wait("submitted key retained", "window.hits===1 && window.originalInput.value===''")
	if ask[bool](d, `JSON.stringify([history.state,location.href,localStorage,sessionStorage]).includes('e\u0301xample')`) {
		t.Fatal("disk key in browser storage")
	}
	d.js("window.resume()")
	d.see("Opening the disks", "Opening now")
	d.js(`const previousFetch = window.fetch; window.progressReads = 0; window.fetch = (url, opts) => { if (url == "/api/unlock" && !opts.method) window.progressReads++; return previousFetch(url, opts) }`)
	if s.locks.key.Load() != " e\u0301xample  " {
		t.Fatal("spaces or combining characters changed")
	}
	s.locks.change("mount")
	d.see("Checking the files")
	if ask[int](d, "window.progressReads") == 0 {
		t.Fatal("progress never read from the status endpoint")
	}
	d.notSee("Your files are ready")
	s.locks.change("done")
	d.see("Your files are ready")
	if s.locks.requests.Load() != 1 {
		t.Fatal("one tap made several requests")
	}
	if strings.Contains(d.text(), "Set up alerts") {
		d.tap("Not now")
	} else {
		d.tap("Go to Home")
	}
	d.see(allGood)
	d.do(chromedp.Reload())
	d.see(allGood)
	d.notSee("Your files are ready")
}

func TestUnlockRecovery(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	s.locks.change("locked")
	d := s.home(still)
	d.see("Use the recovery key")
	d.tap("Use the recovery key")
	d.see("Use your recovery key", "I lost both")
	d.tap("I lost both")
	d.see("Nobody can open these disks without a valid key")
	d.tap("Back to recovery")
	d.see("Recovery key")
	const good = "123455"
	d.fill("Recovery key", strings.Repeat(good+" ", 3)+"123456 "+strings.Repeat(good+" ", 3)+good)
	d.tap("Open the disks")
	d.see("Check group 4")
	d.wantFocus("Recovery key")
	if s.locks.requests.Load() != 0 {
		t.Fatal("the browser sent a mistyped group")
	}
	d.fill("Recovery key", strings.Repeat(good+"-", 7)+good)
	d.tap("Open the disks")
	d.see("Opening the disks")
	if s.locks.key.Load() != strings.Repeat(good, 8) {
		t.Fatal("wrong key")
	}
}

func TestUnlockExistingKey(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	s.locks.change("text")
	d := s.home(still)
	d.see("Use the recovery key")
	d.tap("Use the recovery key")
	d.see("Recovery key")
	d.notSee("eight groups")
	d.fill("Recovery key", " two words  ")
	d.tap("Open the disks")
	d.see("Opening the disks")
	if s.locks.key.Load() != " two words  " {
		t.Fatal("the browser changed a recovery key")
	}
}

func TestUnlockMissing(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	s.locks.change("missing")
	d := s.home(still)
	d.see("Disk 2 is missing", "9PX4")
	d.notSee("Disk passphrase")
	d.tap("Open with the disks that work")
	d.see("Open only Disk 1?", "you can lose files")
	d.tap("Keep the disks locked")
	if s.locks.requests.Load() != 0 {
		t.Fatal("a confirmation opened the disk")
	}
	d.tap("Open with the disks that work")
	d.fill("Disk passphrase", "sample")
	d.tap("Open Disk 1 for reading")
	d.see("Opening the disks")
	if !s.locks.degraded.Load() {
		t.Fatal("missing read-only choice")
	}
	s.locks.change("partial")
	d.see("One copy is open", "read-only")
	d.notSee("Your files are ready")
}

func TestUnlockStaleSelection(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	s.locks.change("locked")
	d := s.home(still)
	d.see("Disk passphrase")
	d.fill("Disk passphrase", "sample")
	s.locks.change("replaced")
	d.tap("Open the disks")
	d.see("The disk list changed", "1X7T")
	if s.locks.requests.Load() != 0 || ask[bool](d, `!!document.querySelector('input[name=secret]')?.value`) {
		t.Fatal("stale attempt")
	}
}

func TestUnlockLostResponse(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	s.locks.change("locked")
	d := s.home(still)
	d.see("Disk passphrase")
	d.js(`const post=window.fetch;window.fetch=async(url,opts)=>{const response=await post(url,opts);if(url=="/api/unlock" && opts.method=="POST")throw Error("connection lost");return response}`)
	d.fill("Disk passphrase", "sample")
	d.tap("Open the disks")
	d.see("Opening the disks")
	d.do(chromedp.Reload())
	d.see("Opening the disks")
	if s.locks.requests.Load() != 1 {
		t.Fatal("disconnection repeated the operation")
	}
}

func TestUnlockUnknown(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	s.locks.change("unknown")
	d := s.home(still)
	d.see("Disk status unknown", "Check progress")
	d.notSee(allGood)
	d.notSee("Disk passphrase")
	s.locks.change("locked")
	d.tap("Check progress")
	d.see("Disk passphrase")
}

func TestUnlockOfflineReconnect(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	s.locks.change("opening")
	d := s.home(still)
	d.see("Opening the disks")
	d.js(`window.dispatchEvent(new Event('offline'))`)
	d.see("Cannot reach the server", "Check progress")
	d.wait("old readings still look current", "!!document.querySelector('.stale .plate')")
	s.locks.change("done")
	d.js(`window.dispatchEvent(new Event('online'))`)
	d.see("Your files are ready")
	if s.locks.requests.Load() != 0 {
		t.Fatal("retried on reconnection")
	}
}

func lockView(t *testing.T, view string) *device {
	t.Helper()
	if view == "member" {
		d := familyDevice(t)
		d.see("The owner must open the disks")
		return d
	}
	s := newSite(t)
	first := view
	if view == "done" || view == "offline" {
		first = "opening"
	}
	s.locks.change(first)
	d := s.home()
	switch view {
	case "recovery", "lost":
		d.see("Use the recovery key")
		d.tap("Use the recovery key")
		d.see("Recovery key")
		if view == "lost" {
			d.tap("I lost both")
			d.see("Both keys are lost")
		}
	case "wrong":
		d.see("Check the keyboard language")
	case "missing":
		d.see("Disk 2 is missing")
	case "alone":
		d.see("Disk 2 is missing")
		d.tap("Open with the disks that work")
		d.see("Open only Disk 1?")
	case "unsafe":
		d.see("cannot confirm a complete copy")
		d.notSee("Open with the disks that work")
	case "partial":
		d.see("One copy is open")
	case "opening":
		d.see("Opening the disks")
	case "mount":
		d.see("Checking the files")
	case "stalled":
		d.see("photos.service", "did not start")
	case "done":
		d.see("Opening the disks")
		s.locks.change("done")
		d.see("Your files are ready")
	case "offline":
		d.see("Opening the disks")
		d.js(`window.fetch=()=>Promise.reject(Error("offline"));window.dispatchEvent(new Event("offline"))`)
		d.see("Cannot reach the server", "Check progress")
	case "four":
		d.see("Disk 4")
	case "locked":
		d.see("The disks are locked")
	default:
		t.Fatal(fmt.Errorf("unknown screen %s", view))
	}
	return d
}

// A cached read from the helper may briefly show the old, healthy disks while
// the independent lock check already reports closed devices.
func TestUnlockReloadAndSignOut(t *testing.T) {
	t.Parallel()
	s := phoneSite(t)
	d := onPhone(s)
	d.wait("no disk snapshot", "!!navigator.serviceWorker.controller && !!localStorage.last")
	s.locks.change("locked")
	d.do(chromedp.Reload())
	d.see("The disks are locked")
	d.notSee(allGood)
	if ask[bool](d, "!!localStorage.last") {
		t.Error("kept old disk readings on a locked server")
	}
	d.fill("Disk passphrase", "not-for-the-next-visitor")
	d.tap("Sign out")
	d.see("I forgot the password")
	d.do(chromedp.Reload())
	d.see("I forgot the password")
	d.notSee("1T4P")
	d.notSee(allGood)
	if ask[bool](d, `!!localStorage.last || JSON.stringify([history.state,localStorage,sessionStorage]).includes('not-for-the-next-visitor')`) {
		t.Fatal("private disk data after sign-out")
	}
}

func TestUnlockOfflineReload(t *testing.T) {
	t.Parallel()
	s := phoneSite(t)
	d := onPhone(s)
	d.wait("no disk snapshot", "!!navigator.serviceWorker.controller && !!localStorage.last")
	s.locks.change("closed")
	d.do(chromedp.Reload())
	d.see("The disks are locked")
	d.notSee(allGood)
	s.stopGate()
	d.do(chromedp.Reload())
	d.see("Cannot reach the server")
	d.notSee("Before that")
	d.notSee("Disk 1")
	d.notSee("Disk passphrase")
	d.notSee(allGood)
}

// A proxy can give up after the helper accepted the POST. Ask for progress
// immediately instead of leaving an active key on the old passphrase form.
func TestUnlockTimeoutResponse(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	s.locks.change("locked")
	d := s.home(still)
	d.see("Disk passphrase")
	d.js(`const post=window.fetch; window.fetch=async(url,opts)=>{
 const response=await post(url,opts)
 return url=="/api/unlock" && opts.method=="POST" ? new Response("",{status:504}) : response
 }`)
	d.fill("Disk passphrase", "sample")
	d.tap("Open the disks")
	d.see("Opening the disks")
	d.notSee("Disk passphrase")
	if s.locks.requests.Load() != 1 {
		t.Fatal("timeout repeated the operation")
	}
}

func TestUnlockMixedServiceStates(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	s.locks.change("mixed")
	d := s.home(still)
	d.see("A service did not start", "photos.service Did not start", "files.service Waiting", "Check progress")
	d.notSee("Your files are ready")
	d.notSee("Disk passphrase")
	d.notSee(allGood)
}

func TestUnlockResume(t *testing.T) {
	for _, tc := range []struct{ view, lead, key string }{
		{"resumeMount", "The disks are open. The server still needs to attach the file system.", "Attach the file system"},
		{"resumeStart", "The server attached the file system. The services still need to start.", "Start the services"},
	} {
		t.Run(tc.view, func(t *testing.T) {
			t.Parallel()
			s := newSite(t)
			s.locks.change(tc.view)
			d := s.home(still)
			d.see("Finish startup", tc.lead, tc.key, "Check progress")
			d.notSee("Disk passphrase")
			d.notSee("Use the recovery key")
			d.notSee("Your files are ready")
			if n := ask[int](d, "document.querySelectorAll('input[name=secret]').length"); n != 0 {
				t.Fatal("asked for another disk key")
			}
			// Exercise a normal response before mounting and a dropped reply
			// after mounting. Both must produce exactly one explicit request.
			d.js(fmt.Sprintf(`const send=window.fetch; window.posts=[]; window.fetch=async(url,opts)=>{
      const isResume=url=="/api/unlock" && opts.method=="POST"
      if(isResume)window.posts.push(JSON.parse(opts.body))
      const response=await send(url,opts)
      if(isResume)window.resumeStatus=response.status
      return isResume && %t ? new Response("",{status:504}) : response
     }`, tc.view == "resumeStart"))
			before := s.looks.Load()
			d.tap("Check progress")
			if ask[int](d, "window.posts.length") != 0 {
				t.Fatal("manual check submitted a retry")
			}
			for end := time.Now().Add(4 * time.Second); s.looks.Load() == before; time.Sleep(25 * time.Millisecond) {
				if time.Now().After(end) {
					t.Fatal("no status read")
				}
			}
			if s.locks.requests.Load() != 0 {
				t.Fatal("automatic retry")
			}
			d.tap(tc.key)
			d.see("Checking the files")
			if !ask[bool](d, `window.resumeStatus===202 && posts.length===1 && Object.keys(posts[0]).sort().join(',')==='degraded,kind,revision' && posts[0].kind==='resume' && posts[0].degraded===false && posts[0].revision==='d'.repeat(64)`) {
				t.Fatal("unexpected retry body")
			}
			if s.locks.key.Load() != "" || s.locks.requests.Load() != 1 || s.locks.degraded.Load() {
				t.Fatal("unexpected disk key or retry")
			}
			s.locks.change("done")
			d.see("Your files are ready")
		})
	}
}

func TestUnlockStaleResume(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	s.locks.change("resumeStart")
	d := s.home(still)
	d.see("Start the services")
	s.locks.change("locked")
	d.tap("Start the services")
	d.see("The disk list changed", "Disk passphrase")
	if s.locks.requests.Load() != 0 {
		t.Fatal("retried after the disks changed")
	}
}
