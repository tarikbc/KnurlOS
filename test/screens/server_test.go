package screens

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/chromedp/cdproto/emulation"
	"github.com/chromedp/cdproto/page"
	"github.com/chromedp/chromedp"
	"github.com/chromedp/chromedp/kb"

	"github.com/tarikbc/KnurlOS/internal/look"
)

const allGood = "Everything is working"

// row is a line of a list that somebody can open.
func row(title string) string {
	return fmt.Sprintf(`//button[contains(@class,"row")][span[contains(@class,"words")]/text()=%q]`, title)
}

func (d *device) open(title string) {
	d.t.Helper()
	d.click(row(title))
}

// rests waits until nothing moves, so that a tap does not miss.
func (d *device) rests() {
	d.t.Helper()
	d.wait("it still moves", "document.getAnimations().every(a => a.playState != 'running' || a.effect.getTiming().iterations == Infinity)")
}

func (d *device) signOut() {
	d.t.Helper()
	d.tap("Server")
	d.see("Jobs")
	d.open("You")
	d.see("owner of this server")
	d.tap("Sign out")
}

// at checks where the address of the browser is.
func (d *device) wantPlace(want string) {
	d.t.Helper()
	var got string
	for range 80 {
		if got = ask[string](d, "decodeURIComponent(location.hash)"); got == want {
			return
		}
		time.Sleep(25 * time.Millisecond)
	}
	d.t.Fatalf("the address says %q, want %q", got, want)
}

func (d *device) wait(what, code string) {
	d.t.Helper()
	for end := time.Now().Add(6 * time.Second); time.Now().Before(end); time.Sleep(25 * time.Millisecond) {
		if ask[bool](d, code) {
			return
		}
	}
	d.t.Fatalf("%s: %s", what, d.text())
}

const (
	noTray = "!document.querySelector('dialog')"
	// lights gives the lights that shine, as a person sees them.
	lights = `[...document.querySelectorAll('.led.ok, .led.warn, .led.bad')].filter(e => e.checkVisibility() &&
		getComputedStyle(e, '::before').backgroundImage != 'none').map(e => e.className.replace('led ', '')).join(' ')`
	hide = `Object.defineProperty(document, 'visibilityState', {value: 'hidden', configurable: true}); document.dispatchEvent(new Event('visibilitychange'))`
	show = `delete document.visibilityState; document.dispatchEvent(new Event('visibilitychange'))`
)

/* ---------- Home ---------- */

func TestHome(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	d := s.home()
	d.see(allGood, "Checked now", "Disk 1", "36 °C", "Disk 2", "37 °C", "5.6 TB used, 6.4 TB free", "Both disks hold the same files.",
		"Immich", "Home Assistant", "Paperless", "recipes", "Off", "Snapshots", "Cloud backup", "04:12, 214 files", "Copy photos", "yesterday, 22:03")
	d.notSee("Check all files") // only three jobs
	d.notSee("System disk")
	d.see("Checked 2 seconds ago")
	if got := ask[string](d, "document.title"); got != allGood+" | KnurlOS" {
		t.Errorf("the title of the page: %q", got)
	}
	d.tap("All jobs")
	d.see("Check all files", "All jobs worked.")
	d.wantPlace("#server/jobs")
}

// The worst finding is the title, the others are a list.
func TestHomeFindings(t *testing.T) {
	t.Parallel()
	s := newSite(t).with(aServer(backupFails))
	s.lines.Store("job:backup.service", []string{"03:31:12  The cloud refuses the key"})
	d := s.home()
	d.see("Cloud backup did not work", "The last try was 6 hours ago.", "See its last lines", "Did not work")
	d.notSee(allGood)
	d.tap("See its last lines")
	d.see("The cloud refuses the key", "Last time", "The last try was 6 hours ago.")
	d.wantPlace("#server/jobs/backup.service")

	s.with(aServer(almostFull, oldDisk, appFails))
	d.do(chromedp.Reload())
	d.do(chromedp.NavigateBack())
	d.do(chromedp.NavigateBack())
	d.see("Almost no space left", "400 GB free on “data”.", "Disk 2 shows signs of age", "8 parts of it do not work any more.", "Disk 2 is too warm", "61 °C", "recipes does not start", "It tried 14 times.")
	if got := ask[string](d, "document.querySelector('h1').innerText"); got != "Almost no space left" {
		t.Errorf("the title is %q", got)
	}
	if got := ask[int](d, "document.querySelectorAll('.findings li').length"); got != 3 {
		t.Errorf("%d findings below the title", got)
	}
	d.open("Disk 2 is too warm")
	d.see("8 bad parts", "It should stay below 60 °C", "31,204 hours", "9PX4")
	d.wantPlace("#server/disks/wd9PX4")
}

// The clock of this device is wrong. All times come from the clock of the server.
func TestWrongClock(t *testing.T) {
	t.Parallel()
	d := newSite(t).home(command(page.AddScriptToEvaluateOnNewDocument, page.AddScriptToEvaluateOnNewDocumentParams{
		Source: "{ const real = Date.now; Date.now = () => real() - 40 * 86400e3 }"}))
	d.see(allGood)
	d.tap("Server")
	d.open("Jobs")
	d.see("Snapshots", "10:00", "04:12", "yesterday, 22:03", "28 December, 11:10")
	d.open("Cloud backup")
	d.see("6 hours ago", "42 minutes", "tomorrow, 03:30", "1.8 GB", "Each day")
}

// The clock of this device goes back while the page is open. What we got before it
// is not new.
func TestClockGoesBack(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	d := s.home()
	d.see(allGood)
	s.stopPanel()
	d.js(`{ const real = Date.now; Date.now = () => real() - 3600e3 }`)
	d.wait("the old answer does not look new", "!document.body.innerText.includes('"+allGood+"')")
	d.seeWithin(30*time.Second, "The panel does not answer")
	s.startPanel()
	d.seeWithin(12*time.Second, allGood)
	before := s.looks.Load()
	d.js(hide)
	d.js(`{ const real = Date.now; Date.now = () => real() - 3600e3 }`)
	d.js(show)
	d.wait("it asks again", "document.body.innerText.includes('Checked now')")
	if s.looks.Load() == before {
		t.Error("it trusts an answer from the future")
	}
}

// The first look is not ready. That is not a fault, and it is not "good".
func TestFirstLook(t *testing.T) {
	t.Parallel()
	s := newSite(t).with(aServer(firstLook))
	d := s.home()
	d.see("Checking the server", "It still reads the health of the disks.", "Reading")
	if got := ask[string](d, "(() => { const h = document.querySelector('.head'); return h.querySelector('.led') ? 'light' : '' })()"); got != "" {
		t.Error("the title has a light")
	}
	d.tap("Server")
	d.see("Disks")
	d.notSee("Healthy")
	s.with(aServer())
	d.tap("Home")
	d.seeWithin(14*time.Second, allGood)
}

func TestPlainServer(t *testing.T) {
	t.Parallel()
	d := newSite(t).with(aServer(plain)).home()
	d.see(allGood, "System disk", "6.2 GB used, 48 GB free", "This server has one copy of each file.")
	d.notSee("Apps Jobs") // the names in the main switch are "Home Apps Server"
	if n := ask[int](d, "document.querySelectorAll('.side .section').length"); n != 0 {
		t.Errorf("%d empty parts", n)
	}
	d.tap("Apps")
	d.see("Docker is not installed on this server.", "640 MB of 16 GB used")
	d.notSee("Virtual machines")
	d.tap("Server")
	d.see("None yet")
	d.open("Jobs")
	d.see("No jobs yet.")
	d.notSee("All jobs worked.")
}

func TestHelperStops(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	d := s.home()
	d.see(allGood)
	s.facts.Store(nil)
	d.seeWithin(15*time.Second, "The panel cannot see everything", "It cannot read the server.")
	d.notSee(allGood)
	if got := ask[string](d, lights); got != "warn" {
		t.Errorf("old lights shine: %q", got)
	}
	d.notSee("Both disks hold the same files.") // that was before
	d.notSee("The rest is correct.")
	s.with(aServer())
	d.seeWithin(6*time.Second, allGood, "Both disks hold the same files.")
}

// First the panel stops, then all.
func TestNoAnswer(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	d := s.home()
	d.see(allGood)
	s.stopPanel()
	d.seeWithin(30*time.Second, "The panel does not answer", "The last answer came 2")
	d.notSee(allGood)
	s.stopGate()
	d.seeWithin(10*time.Second, "Cannot reach the server", "This does not mean that it stopped.", "Is the server on?", "Are you at home?", "Are you away?", "Before that", "5.6 TB used")
	if got := ask[string](d, lights); got != "" {
		t.Errorf("a light shines: %q", got)
	}
	d.tap("Try again")
	d.see("There is still no answer.")
	d.tap("Apps")
	d.see("Cannot reach the server")
}

// The phone was in a pocket for 10 minutes. Until the new answer is here, nothing
// may look as if it is true now.
func TestPhoneWakes(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	d := s.home()
	d.see(allGood)
	d.js(hide)
	s.with(aServer(backupFails)).slow.Store(1500)
	d.js(`(() => { const real = Date.now; Date.now = () => real() + 600000 })()`)
	d.js(show)
	d.see("Checking the server")
	d.notSee(allGood)
	d.notSee("Cannot reach the server")
	d.notSee("Both disks hold the same files.")
	if got := ask[string](d, lights); got != "" {
		t.Errorf("a light shines: %q", got)
	}
	d.see("Cloud backup did not work")
	if got := ask[string](d, lights); !strings.Contains(got, "ok") {
		t.Errorf("the lights stay dark: %q", got)
	}
}

func TestHiddenPageAsksNothing(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	d := s.home()
	d.see(allGood)
	time.Sleep(11 * time.Second)
	if n := s.looks.Load(); n != 2 {
		t.Errorf("%d questions in 11 seconds", n)
	}
	// The page goes away while it waits for an answer.
	s.slow.Store(1000)
	d.js("{ const real = Date.now; Date.now = () => real() + 60000 }" + hide + ";" + show + ";" + hide)
	time.Sleep(2 * time.Second)
	before := s.looks.Load()
	time.Sleep(22 * time.Second)
	if n := s.looks.Load(); n != before {
		t.Errorf("%d questions while nobody looks", n-before)
	}
	d.js(show)
	d.see("Checked now")
	if n := s.looks.Load(); n != before+1 {
		t.Errorf("%d questions after that", n-before)
	}
}

func TestSignedOutElsewhere(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	d := s.home()
	d.see(allGood)
	d.tap("Apps")
	d.open("Jellyfin")
	d.see("Open Jellyfin")
	if _, err := s.store.ResetOwner(t.Context(), s.code(), "new password"); err != nil {
		t.Fatal(err)
	}
	d.seeWithin(14*time.Second, "I forgot the password")
	d.wait("the details stay", noTray)
	for _, text := range []string{"Jellyfin", "Apps", "nas"} {
		d.notSee(text)
	}
	if got := ask[string](d, "location.hash + document.title"); got != "Sign in | KnurlOS" {
		t.Errorf("the browser still says %q", got)
	}
}

func TestTextsOfAppsAreText(t *testing.T) {
	t.Parallel()
	s := newSite(t).with(aServer(longNames))
	s.lines.Store("app:"+evil, []string{"start", evil})
	d := s.home()
	d.see(allGood, evil)
	d.tap("Apps")
	d.rests()
	d.click(`//button[contains(@class,"row")][contains(., "<img")]`)
	d.see("start " + evil)
	if got := ask[int](d, "document.querySelectorAll('main img, dialog img').length"); got != 0 {
		t.Fatal("a name became a part of the page")
	}
	d.do(chromedp.Reload())
	d.see("start " + evil)
}

func TestTapOnAnApp(t *testing.T) {
	t.Parallel()
	d := newSite(t).with(aServer(appFails, func(f *look.Facts) { f.Apps.Values[6].Ports = []int{3000} })).home()
	d.see("recipes does not start")
	got := ask[string](d, `[...document.querySelectorAll('a.app')].map(a => a.innerText.trim() + ' ' + a.href + ' ' + a.target + ' ' + a.rel).join('; ')`)
	if want := "Jellyfin http://localhost:8096/ _blank noopener"; !strings.Contains(got, want) {
		t.Errorf("no %q in %s", want, got)
	}
	if strings.Contains(got, "Syncthing") || strings.Contains(got, "recipes") {
		t.Errorf("an app with two ports, or one that does not start, opens a page: %s", got)
	}
	d.click(`//button[contains(@class,"app")][contains(., "Syncthing")]`)
	d.see("8384, 22000", "The panel does not know which one is the page.", "95 MB", "For 4 days")
	d.wantPlace("#home/app/syncthing")
}

func TestBackAndReload(t *testing.T) {
	t.Parallel()
	d := newSite(t).home()
	d.see(allGood)
	d.tap("Apps")
	d.open("Jellyfin")
	d.see("Open Jellyfin")
	d.wantPlace("#apps/jellyfin")
	d.do(chromedp.Reload())
	d.see("Open Jellyfin")
	d.do(chromedp.NavigateBack())
	d.wait("the details stay", noTray)
	d.see("Vaultwarden", "6.9 GB of 16 GB used")
	d.wantPlace("#apps")
	d.do(chromedp.NavigateBack())
	d.see(allGood)

	// A finding opens the details in another place. Back goes to that place first.
	d.click(`.bay:nth-child(2)`)
	d.see("Serial number", "9PX4")
	d.wantPlace("#home/disk/wd9PX4")
	d.click(`.x`)
	d.wait("the details stay", noTray)
	d.see(allGood)
	d.wantPlace("")
	d.tap("Server")
	d.open("Disks")
	d.see("All disks are healthy.")
	d.tap("Back")
	d.see("Alex", "Jobs")
	d.wantPlace("#server")
}

// Somebody closes the details and taps something else at once. The details still
// go down, but they must not take that tap.
func TestTapWhileTheDetailsClose(t *testing.T) {
	t.Parallel()
	d := newSite(t).home()
	d.click(`.bay:nth-child(2)`)
	d.see("Serial number", "9PX4")
	d.rests()
	d.js("window.bay = document.querySelector('.bay')")
	got := ask[string](d, `new Promise(done => {
		const e = document.querySelector('dialog'), box = bay.getBoundingClientRect()
		const leaves = () => {
			if (e.isConnected && e.matches('.out')) return requestAnimationFrame(leaves)
			const at = document.elementFromPoint(box.x + 20, box.y + 20)
			done([e.isConnected && 'they still go down', at.closest('.bay') == bay ? 'the tap counts' : 'the tap is lost on ' + at.tagName, 'the focus is on ' + document.activeElement.className].join(', '))
		}
		document.querySelector('.x').click()
		leaves()
	})`)
	if got != "they still go down, the tap counts, the focus is on bay" {
		t.Error(got)
	}
	d.wait("the details stay", noTray)
}

// Somebody opens an address with details, so there is nothing to go back to.
func TestAddressWithDetails(t *testing.T) {
	t.Parallel()
	d := newSite(t).home()
	d.see(allGood)
	for _, place := range []string{"#server/jobs/backup.service", "#apps/%E0%A4%A", "#apps/none", "#server/what", "#x/y"} {
		d.do(chromedp.Navigate("about:blank"), chromedp.Navigate(d.url+place))
		switch place {
		case "#server/jobs/backup.service":
			d.see("Name in Debian")
			d.keys(kb.Escape)
			d.wait("the details stay", noTray)
			d.see("All jobs worked.")
			d.wantPlace("#server/jobs")
		case "#apps/none":
			d.see("It is not on this server any more.")
		case "#server/what":
			d.see("Disks", "Jobs", "Safe address", "You")
		default:
			d.see(allGood)
		}
	}
}

func TestServerWithTheKeyboard(t *testing.T) {
	t.Parallel()
	d := newSite(t).home()
	d.see(allGood)
	d.wantFocus(allGood)
	d.keys(kb.Tab)
	if got := d.focus(); !strings.HasPrefix(got, "Disk 1") {
		t.Errorf("first the disks, not %q", got)
	}
	d.keys(kb.Enter)
	d.see("Serial number")
	inside := "document.activeElement.closest('dialog') != null"
	d.wait("the focus is not in the details", inside)
	if name := ask[string](d, "(e => document.getElementById(e.getAttribute('aria-labelledby')).innerText)(document.querySelector('dialog'))"); !strings.HasPrefix(name, "Disk 1") {
		t.Errorf("the details have the name %q", name)
	}
	d.keys(kb.Escape)
	d.wait("the details stay", noTray)
	if got := d.focus(); !strings.HasPrefix(got, "Disk 1") {
		t.Errorf("the focus does not come back: %q", got)
	}
	got := ask[string](d, `(() => {
		const bad = [], all = s => [...document.querySelectorAll(s)];
		if (all('h1').length != 1 || all('main').length != 1 || !all('nav').length) bad.push('one title, one main part, one switch');
		if (all('nav [aria-current=page]').map(e => e.innerText).join() != 'Home') bad.push('where am I');
		for (const e of all('button, a')) if (!e.innerText.trim() && !e.ariaLabel) bad.push(e.outerHTML);
		for (const e of all('svg')) if (!e.closest('[aria-hidden=true]')) bad.push('picture');
		if (document.querySelector('h1').ariaLive != 'polite') bad.push('a new title is silent');
		return bad.join('; ')
	})()`)
	if got != "" {
		t.Error(got)
	}
}

// A new answer changes only what is new: the focus, the open details and the
// lines of the log stay.
func TestNewAnswerDisturbsNobody(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	s.lines.Store("app:recipes", []string{"first"})
	d := s.home()
	d.see(allGood)
	d.do(chromedp.Focus(row("Cloud backup")))
	d.js("window.old = document.activeElement")
	s.with(aServer(appFails))
	d.seeWithin(14*time.Second, "recipes does not start")
	if !ask[bool](d, "document.activeElement == window.old && window.old.innerText.startsWith('Cloud backup')") {
		t.Errorf("the focus is on %q", d.focus())
	}
	d.tap("See its last lines")
	d.see("first", "It tried 14 times.")
	s.lines.Store("app:recipes", []string{"second"})
	d.js("window.old = document.querySelector('.log li')")
	s.with(aServer(appFails, func(f *look.Facts) { f.Apps.Values[6].Tries = 15 }))
	d.seeWithin(14*time.Second, "It tried 15 times.")
	if !ask[bool](d, "window.old.isConnected && window.old.innerText == 'first'") {
		t.Error("the lines were loaded again")
	}
	d.tap("Load again")
	d.see("second")
	s.with(aServer(func(f *look.Facts) { f.Apps.Values = f.Apps.Values[:6] }))
	d.seeWithin(14*time.Second, "It is not on this server any more.")
	d.notSee("second")
}

func TestLessMotionOnHome(t *testing.T) {
	t.Parallel()
	d := newSite(t).home(still)
	d.see(allGood)
	d.click(`.bay`)
	d.see("Serial number")
	if moving := ask[int](d, "document.getAnimations().filter(a => a.effect.getTiming().duration > 1).length"); moving != 0 {
		t.Errorf("%d things move", moving)
	}
}

// This test runs alone, because it measures time.
func TestHomeIsSmallAndFast(t *testing.T) {
	s := newSite(t)
	d := s.home(command(emulation.SetCPUThrottlingRate, emulation.SetCPUThrottlingRateParams{Rate: 4}))
	d.see(allGood)
	d.do(command(page.AddScriptToEvaluateOnNewDocument, page.AddScriptToEvaluateOnNewDocumentParams{Source: `
		const look = () => document.querySelector('h1')?.textContent == 'Everything is working' ? window.home = performance.now() : requestAnimationFrame(look)
		look()`}))
	best := 1e9
	for range 4 {
		d.do(chromedp.Reload())
		d.wait("no Home", "window.home > 0")
		best = min(best, ask[float64](d, "window.home"))
	}
	t.Logf("Home after %.0f ms", best)
	if best > 1000 {
		t.Error("that is too slow")
	}
	fresh := s.device()
	fresh.signIn("Alex", "correct horse")
	fresh.see(allGood)
	bytes := ask[int](fresh, "[...performance.getEntriesByType('resource'), ...performance.getEntriesByType('navigation')].reduce((sum, e) => sum + e.transferSize, 0)")
	t.Logf("Home needs %d bytes", bytes)
	if bytes < 50_000 || bytes > 200_000 {
		t.Error("that is not possible, or too much")
	}
}

/* ---------- Disks ---------- */

func disksOf(t *testing.T, s *site) *device {
	t.Helper()
	d := s.home()
	d.tap("Server")
	d.open("Disks")
	return d
}

func TestDisks(t *testing.T) {
	t.Parallel()
	d := disksOf(t, newSite(t))
	d.see("All disks are healthy.", "Two copies", "md RAID 1, Btrfs", "Both disks hold the same files.", "Other disks", "System disk", "6.2 GB of 54 GB used")
	d.notSee("one copy")
	d.open("System disk")
	d.see("Built-in storage, 62 GB", "0x1a2b")
	d.notSee("Health")
}

// A sleeping disk is not read. Until it was read one time, nobody knows if it is
// healthy, so nothing is green.
func TestDisksThatSleep(t *testing.T) {
	t.Parallel()
	s := newSite(t).with(aServer(asleep))
	d := s.home()
	d.see("No fault so far", "The panel did not read the health of Disk 1 and the health of Disk 2 yet.", "Sleeps")
	d.notSee(allGood)
	d.notSee("°C")
	if got := ask[string](d, "[...document.querySelectorAll('.head .led, .bay .led')].map(l => l.className).join()"); strings.Contains(got, "ok") {
		t.Errorf("a green light: %q", got)
	}
	d.tap("Server")
	d.see("Both disks hold the same files.")
	d.notSee("Healthy")
	d.open("Disks")
	d.see("Two copies", "Sleeps")
	d.notSee("healthy")
	d.click(`.bay`)
	d.see("Not read yet", "The panel does not wake it only to look.")
	d.do(chromedp.NavigateBack())

	// They wake up, and then they sleep again.
	s.with(aServer())
	d.seeWithin(14*time.Second, "36 °C", "All disks are healthy.")
	s.with(aServer(asleep))
	d.seeWithin(14*time.Second, "Sleeps")
	d.click(`.bay`)
	d.see("Healthy", "Last read: today", "The panel does not wake it only to look.")
	d.notSee("Not read yet")
	d.do(chromedp.NavigateBack())
	d.tap("Home")
	d.see(allGood)
}

// A disk said that it will fail. It sleeps now, and it will still fail.
func TestDiskThatFailsAndSleeps(t *testing.T) {
	t.Parallel()
	s := newSite(t).with(aServer(diskFails))
	d := s.home()
	d.see("Disk 2 says that it will fail")
	s.with(aServer(asleep))
	d.do(chromedp.Reload())
	d.see("Disk 2 says that it will fail", "Last read: today.", "Sleeps")
	d.notSee(allGood)
	d.tap("See the disk")
	d.see("It will fail", "The disk sleeps")
}

// Some files had all their copies on disks that have a fault.
func TestLostFiles(t *testing.T) {
	t.Parallel()
	s := newSite(t).with(aServer(fourDisks))
	d := s.home()
	d.see(allGood)
	s.with(aServer(lost))
	d.do(chromedp.Reload())
	d.see("Disk 4 is not here", "Some files cannot be read without it. Its label says 9PX4.", "One disk stopped", "Some files cannot be read any more.")
	d.notSee("Your files are safe")
	d.tap("Server")
	d.open("Disks")
	d.see("One disk stopped")
	d.notSee("If one disk stops, files are lost.") // some are lost already
	d.notSee("One copy")                           // not of these
}

// One disk can have two storages, for example the system and the films.
func TestDiskWithTwoStorages(t *testing.T) {
	t.Parallel()
	two := func(f *look.Facts) {
		f.Storages.Values = append(f.Storages.Values, look.Storage{ID: "films", Name: "films", Kind: "ext4", Layers: []string{"ext4"}, Used: 300 * gb, Free: 700 * gb, Want: 1, Have: 1, Counted: true, Fixed: true, Disks: []string{hdd(2).ID}})
	}
	s := newSite(t).with(aServer(two))
	d := disksOf(t, s)
	d.see("films", "Both disks hold the same files.")
	s.with(aServer(without(2)))
	d.do(chromedp.Reload())
	d.see("Disk 2 is not here", "Last seen: today. Its label says 9PX4.")
	d.notSee("Your files are safe")
	d.notSee("Both disks hold the same files.")
	d.wait("the disk is beside the other one", "[...document.querySelectorAll('.columns .bay')].map(b => b.dataset.key).join() == 'wd7KD2,wd9PX4'")
}

// No number is better than a wrong one.
func TestStorageThatNobodyCanMeasure(t *testing.T) {
	t.Parallel()
	d := newSite(t).with(aServer(cannotMeasure)).home()
	d.see("The panel cannot see everything", "It cannot read the space on data.")
	d.notSee("0 GB")
	d.notSee("0 MB")
	d.tap("Server")
	d.open("Disks")
	d.see("The panel cannot see everything", "Nobody can see how much is used.", "Both disks hold the same files.")
	d.notSee("0 GB")
	d.notSee("0 MB")
}

func TestSystemOnAMemoryCard(t *testing.T) {
	t.Parallel()
	d := newSite(t).with(aServer(memoryCard)).home()
	d.see(allGood, "System disk", "6.2 GB used, 48 GB free")
	d.tap("Server")
	d.open("Disks")
	d.click(`.bay`)
	d.see("Memory card, 62 GB", "SD64G")
	d.notSee("Health")
}

func TestKindsOfStorage(t *testing.T) {
	t.Parallel()
	raid5 := func(f *look.Facts) {
		fourDisks(f)
		f.Storages.Values[0].Layers = []string{"md RAID 5", "ext4"}
	}
	stripes := func(f *look.Facts) {
		s := &f.Storages.Values[0]
		s.Layers, s.Spare = []string{"Btrfs raid0"}, 0
	}
	blind := func(f *look.Facts) { f.Storages.Values[0].Spare = -1 }
	noDisk := func(f *look.Facts) { f.Disks.Values = append(f.Disks.Values, hdd(3)) }
	twoOnOne := func(f *look.Facts) {
		oneDisk(f)
		f.Storages.Values[1].Disks = []string{hdd(1).ID}
		f.Disks.Values = f.Disks.Values[:1]
	}
	stick := func(f *look.Facts) {
		f.Disks.Values = append(f.Disks.Values, look.Disk{ID: "stick", Model: "Stick", Serial: "S1", Size: 32 * gb, Kind: "ssd", Outside: true})
		f.Storages.Values = append(f.Storages.Values, look.Storage{ID: "s", Name: "holiday", Kind: "ext4", Layers: []string{"ext4"}, Used: 31 * gb, Free: gb, Want: 1, Have: 1, Disks: []string{"stick"}})
	}
	for name, c := range map[string]struct {
		change    func(f *look.Facts)
		see, not  []string
		homeDisks int
	}{
		"four disks":       {fourDisks, []string{"Two copies", "Btrfs raid1", "Disk 4", "One disk can stop, and no file is lost."}, []string{"Both disks"}, 4},
		"RAID 5":           {raid5, []string{"Spread over 4 disks", "One disk can stop, and no file is lost."}, []string{"Two copies"}, 4},
		"no copies":        {stripes, []string{"One copy", "If one disk stops, files are lost."}, nil, 2},
		"not known":        {blind, []string{"Storage", "The panel cannot see how many copies there are."}, []string{"One copy", "Two copies"}, 2},
		"one disk":         {oneDisk, []string{"One copy", "ext4", "This server has one copy of each file.", "1.2 TB used, 2.6 TB free"}, nil, 1},
		"a copy runs":      {copying, []string{"The second copy is made", "40 %", "The second copy is not ready"}, []string{"Both disks hold", "one copy of each"}, 2},
		"locked":           {locked, []string{"The disks are locked", "Locked disks", "Locked"}, []string{"Healthy", "healthy"}, 2},
		"a disk without":   {noDisk, []string{"Disk 3", "12 TB. The panel sees no files on it."}, []string{"Empty"}, 2},
		"system with data": {twoOnOne, []string{"data", "System disk", "1.2 TB used"}, nil, 1},
		"a stick":          {stick, []string{"USB disk", "holiday", "31 GB of 32 GB used"}, []string{"Almost no space"}, 2},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			d := disksOf(t, newSite(t).with(aServer(c.change)))
			d.see(c.see...)
			for _, text := range c.not {
				d.notSee(text)
			}
			d.tap("Home")
			d.wait("disks on Home", fmt.Sprintf("document.querySelectorAll('.home .bay').length == %d", c.homeDisks))
		})
	}
}

// The health was not read in time. Its old values must not look good.
func TestOldHealth(t *testing.T) {
	t.Parallel()
	d := disksOf(t, newSite(t).with(aServer(func(f *look.Facts) { f.Health.Problem, f.Health.At = look.Timeout, clock.Add(-10*time.Minute) })))
	d.see("The panel cannot see everything", "Not read")
	d.notSee("°C")
	d.notSee("ealthy")
	d.click(`.bay`)
	d.see("Serial number")
	d.notSee("Healthy")
}

func TestDiskIsGone(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	d := s.home()
	d.see(allGood)
	s.with(aServer(without(2)))
	d.do(chromedp.Reload())
	d.see("Disk 2 is not here", "Your files are safe on the other disks. Its label says 9PX4.", "Not here")
	d.notSee("Both disks hold the same files.")
	d.notSee("files are lost") // nobody knows this before the disk is found
	d.tap("What to do")
	d.see("The server had it before.", "Shut down the server", "Find the disk with 9PX4 on its label.", "It is not part of this server any more")
	d.open("It is not part of this server any more")
	d.see("The panel stops to look for Disk 2.")
	d.tap("Keep it")
	d.notSee("The panel stops to look for Disk 2.")
	d.open("It is not part of this server any more")
	d.tap("Do not look for it any more")
	d.wait("the details stay", noTray)
	d.see("One disk stopped") // the storage still wants two disks
	d.notSee("Disk 2 is not here")
	d.tap("Home")
	d.see("One disk stopped")
}

// The only disk of a storage is gone, so the storage is gone too. The page Disks
// must still show it.
func TestStorageIsGone(t *testing.T) {
	t.Parallel()
	s := newSite(t).with(aServer(oneDisk))
	d := s.home()
	d.see(allGood)
	s.with(aServer(oneDisk, func(f *look.Facts) {
		f.Storages.Values, f.Disks.Values, f.Health.Values = f.Storages.Values[1:], f.Disks.Values[1:], nil
	}))
	d.tap("Server")
	d.open("Disks")
	d.seeWithin(14*time.Second, "Disk 1", "Not here")
	d.click(`.bay`)
	d.see("7KD2", "It is not part of this server any more")

	b := newSite(t).with(aServer(oneDisk))
	e := b.home()
	e.see(allGood)
	b.with(aServer(oneDisk, func(f *look.Facts) { f.Storages.Values = f.Storages.Values[1:] }))
	e.do(chromedp.Reload())
	e.see("“data” is not here")
	e.tap("See the disks")
	e.see("Last seen: today.", "It is not part of this server any more")
	e.open("It is not part of this server any more")
	e.tap("Do not look for it any more")
	e.wait("it is still here", "!document.body.innerText.includes('“data”')")
	e.tap("Home")
	e.see(allGood)
}

/* ---------- Apps ---------- */

func TestApps(t *testing.T) {
	t.Parallel()
	s := newSite(t).with(aServer(appFails))
	s.lines.Store("app:immich", []string(nil))
	d := s.home()
	d.see("recipes does not start")
	d.tap("Apps")
	d.see("6.9 GB of 16 GB used", "Immich", "1.4 GB of memory", "On", "It tried 14 times", "Fault", "Virtual machines", "Debian", "2 GB of memory", "Windows")
	if got := ask[string](d, `(() => {
		const slot = document.querySelector('.memory .slot'), all = [...slot.children].map(e => e.getBoundingClientRect()), box = slot.getBoundingClientRect()
		const sum = all.reduce((n, r) => n + r.width, 0), used = sum / box.width
		return all.at(-1).right > box.right ? 'too long' : used < .4 || used > .47 ? 'it shows ' + used : ''
	})()`); got != "" {
		t.Errorf("the memory: %s", got)
	}
	d.open("Immich")
	d.see("Open Immich", "2283", "It wrote nothing yet.")
	d.js("window.addEventListener('click', e => { window.opens = !e.defaultPrevented; e.preventDefault() })")
	d.rests()
	d.click(`dialog a.key`)
	d.wait("the link in the details does nothing", "window.opens")
	d.keys(kb.Escape)
	d.wait("the details stay", noTray)
	d.open("Debian")
	d.see("Virtual machine", "2 GB")
	d.notSee("Last lines")
	d.wantPlace("#apps/machine/Debian")
	d.do(chromedp.NavigateBack())
	d.wait("the details stay", noTray)
	d.open("Jellyfin")
	d.see("The lines cannot be read now.")
}

func TestManyAppsInTheMemory(t *testing.T) {
	t.Parallel()
	d := newSite(t).with(aServer(func(f *look.Facts) {
		f.Apps.Values = nil
		for i := range 90 {
			f.Apps.Values = append(f.Apps.Values, app(fmt.Sprintf("app-%02d", i), 170, 8000+i))
		}
		f.Memory.Values.Used, f.Memory.Values.Free = 14000*mib, 2384*mib // the apps say more than that
	})).home()
	d.see(allGood)
	d.tap("Apps")
	d.see("app-89")
	if !ask[bool](d, `(s => s.lastElementChild.getBoundingClientRect().right <= s.getBoundingClientRect().right)(document.querySelector('.memory .slot'))`) {
		t.Error("the parts are longer than the bar")
	}
}

func TestAppsThatCannotBeSeen(t *testing.T) {
	t.Parallel()
	s := newSite(t).with(aServer(noApps))
	d := s.home()
	d.see("The panel cannot see everything", "It cannot read the apps.", "They cannot be read now. This does not mean that they stopped.")
	d.tap("Apps")
	d.see("They cannot be read now.")
	d.notSee("No apps yet")
	s.with(aServer(func(f *look.Facts) { f.Machines.Problem = look.Timeout }))
	d.seeWithin(14*time.Second, "Immich", "Virtual machines They cannot be read now.")
	d.notSee("Debian")
	s.with(aServer(dockerOff))
	d.tap("Home")
	d.seeWithin(14*time.Second, "The apps are off", "Docker does not run.")
	d.tap("How to start them")
	d.see("sudo systemctl start docker")
}

// On a computer the details are beside the apps.
func TestAppsOnAComputer(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	s.lines.Store("app:immich", []string{"immich is ready"})
	s.lines.Store("app:jellyfin", []string{"jellyfin is ready"})
	d := s.home(size(1440, 900))
	d.see(allGood, "nas")
	d.tap("Apps")
	d.see("Open Immich", "immich is ready")
	d.click(`//button[contains(@class,"tile")][contains(., "Jellyfin")]`)
	d.see("Open Jellyfin", "jellyfin is ready")
	d.notSee("immich is ready")
	d.wantPlace("#apps/jellyfin")
	d.wait("a tray", noTray)
	d.do(chromedp.NavigateBack())
	d.see(allGood) // the choice of an app is not a step
	d.tap("Server")
	d.see("Two copies", "All disks are healthy.")
	d.tap("Jobs")
	d.see("All jobs worked.")
	d.wantFocus("Jobs")
}

/* ---------- Jobs, service, you ---------- */

func TestJobs(t *testing.T) {
	t.Parallel()
	d := newSite(t).with(aServer(manyJobs)).home()
	d.see("Cloud backup did not work")
	d.tap("Server")
	d.see("3 need your attention")
	d.open("Jobs")
	d.see("Did not work", "Late", "It should run each day. The last time was 4 days ago.", "Will not run", "Runs now", "Started 2 hours ago",
		"Did not run yet", "Next: tomorrow, 08:00", "Turned off", "Worked")
	d.notSee("All jobs worked.")
	got := strings.Split(ask[string](d, `[...document.querySelectorAll('.screen .row .words')].map(e => e.firstChild.data).join('|')`), "|")
	if want := []string{"Clean up", "Cloud backup", "Copy to the other house"}; !slices.Equal(slices.Sorted(slices.Values(got[:3])), want) || got[3] != "Check all files" {
		t.Errorf("the order: %q", got)
	}
	d.open("Clean up")
	d.see("sudo systemctl start clean.timer")
	d.keys(kb.Escape)
	d.wait("the details stay", noTray)
	d.open("Copy to the other house")
	d.see("Files 1", "movies.json")
	d.notSee("Last lines") // it is not a service of this server
}

// Debian starts no job if something that it needs is not there.
func TestJobThatWasSkipped(t *testing.T) {
	t.Parallel()
	d := newSite(t).with(aServer(jobSkipped)).home()
	d.see("Cloud backup did not run", "Its timer started it 2 hours ago, but Debian skipped it.", "Did not run")
	d.tap("See its last lines")
	d.see("Last time", "6 hours ago")
	if got := ask[string](d, "document.querySelector('[data-key=last] .value').innerText"); got != "Did not run" {
		t.Errorf("the last time it %q", got)
	}
}

// A job that did not run yet did not work yet.
func TestJobThatNeverRan(t *testing.T) {
	t.Parallel()
	d := newSite(t).with(aServer(func(f *look.Facts) {
		f.Jobs.Values = f.Jobs.Values[:1]
		f.Jobs.Values[0].Start, f.Jobs.Values[0].End, f.Jobs.Values[0].Result = time.Time{}, time.Time{}, "never"
	})).home()
	d.see(allGood, "Did not run yet")
	d.tap("Server")
	d.see("1 job")
	d.notSee("All worked")
	d.open("Jobs")
	d.see("Next: tomorrow, 03:30")
	d.notSee("All jobs worked.")
	d.open("Cloud backup")
	d.see("Last time", "Did not run yet")
	d.notSee("It took")
}

func TestServiceWithAFault(t *testing.T) {
	t.Parallel()
	s := newSite(t).with(aServer(serviceFails))
	d := s.home()
	d.see("smbd has a fault", "It is a part of Debian, not of an app.")
	d.tap("How to see why")
	d.see("systemctl status smbd")
	if got := ask[int](d, "document.querySelector('dialog').innerText.split('smbd has a fault').length"); got != 2 {
		t.Error("the details say the same two times")
	}
	d.wantPlace("#home/service/smbd")
	s.with(aServer())
	d.seeWithin(14*time.Second, "It has no fault any more.")
}

func TestYou(t *testing.T) {
	t.Parallel()
	d := newSite(t).home()
	d.see(allGood)
	d.signOut()
	d.see("I forgot the password")
	d.notSee("nas")
	if got := ask[string](d, "location.hash"); got != "" {
		t.Errorf("the address still says %q", got)
	}
}
