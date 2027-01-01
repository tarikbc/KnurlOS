package screens

import (
	"context"
	"database/sql"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/chromedp/chromedp"
	"github.com/chromedp/chromedp/kb"

	"github.com/tarikbc/KnurlOS/internal/storage"
)

func TestStorageSetupOffer(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	d := s.device(still)
	d.see("Setup code")
	d.fill("Setup code", s.code())
	d.tap("Start")
	d.see("Choose a username")
	d.fill("Username", "Owner")
	d.fill("Password for the panel", "correct horse")
	d.tap("Create account")
	d.see(allGood, "Disk setup")
	d.tap("Disk setup")
	d.wantPlace("#server/storage")
	d.do(chromedp.NavigateBack())
	d.see(allGood)
	d.do(chromedp.Reload())
	d.see(allGood)
	d.notSee("Disk setup")
}

func TestStorageFamily(t *testing.T) {
	t.Parallel()
	d := familyDevice(t)
	d.see("The owner must open the disks")
	d.js("location.hash='#server/storage'")
	d.wantPlace("#server/storage")
	d.see("The owner must open the disks")
	d.notSee("Disk setup")
	if ask[bool](d, "performance.getEntriesByType('resource').some(e=>e.name.includes('/storage'))") {
		t.Fatal("a family session loaded storage data")
	}
}

func TestStorageOnDemand(t *testing.T) {
	t.Parallel()
	d := newSite(t).home(still)
	d.see(allGood)
	if ask[bool](d, "performance.getEntriesByType('resource').some(e=>e.name.includes('/storage'))") {
		t.Fatal("Home loaded storage data")
	}
	d.tap("Server")
	d.open("Disks")
	d.see("Disk setup")
	d.tap("Disk setup")
	d.wantPlace("#server/storage")
	d.see("Check the disks again")
}

// The panel must send only the IDs of the folders the owner selected.
func TestKeepScreens(t *testing.T) {
	t.Parallel()
	s := storageSite(t, "kept")
	d := s.diskSetup()
	d.open("Review Disk 1 · D001")
	d.see("Keep the files", "<b>Trips</b>", "Some features need Btrfs")
	if ask[bool](d, "!!document.querySelector('.storage-flow input:checked, .storage-flow bdi b')") {
		t.Fatal("default sharing or markup in a folder name")
	}
	d.tap("Review changes")
	d.see("No group access", "knurlos/")
	d.tap("Change folders")
	d.click("//label[.//bdi[text()='<b>Trips</b>']]")
	d.tap("Review changes")
	d.see("Group access", "<b>Trips</b>", "knurlos-files")
	d.notSee("Other files")
	d.tap("Check the owner")
	d.see("Check the disk labels")
	d.tap("Keep the files")
	d.see("Operation complete")
	s.storage.want(t, "keep", 1, "folder-id")
}

func TestStorageCollision(t *testing.T) {
	t.Parallel()
	d := storageSite(t, "collision").diskSetup()
	d.open("Review Disk 1 · D001")
	d.see("already uses the name knurlos/")
	d.notSee("Review changes")
	d.notSee("New layout")
}

func TestStorageUnknown(t *testing.T) {
	t.Parallel()
	d := storageSite(t, "unknown").diskSetup()
	d.see("Use the original system", "ZFS", "Debian")
	d.notSee("New layout")
	d.notSee("Empty")
}

func TestStorageLayoutScreens(t *testing.T) {
	t.Parallel()
	d := storageSite(t, "blank").diskSetup()
	d.tap("New layout")
	for n := 1; n <= 4; n++ {
		d.click(fmt.Sprintf("//label[.//bdi[contains(text(),'D00%d')]]", n))
		d.tap("Compare layouts")
		d.see("Estimated usable space", "One copy")
		if got := ask[int](d, "document.querySelectorAll('.lane').length"); got != n {
			t.Fatalf("got %d sample disks", got)
		}
		if got := ask[int](d, "+document.querySelector('input[name=copies]:checked').value"); got != min(n, 2) {
			t.Fatalf("got %d copies", got)
		}
		for k := 1; k <= min(3, n); k++ {
			d.click(fmt.Sprintf("input[name=copies][value='%d']", k))
			for off := 1; off <= k; off++ {
				d.click(fmt.Sprintf(".lane:nth-of-type(%d)", off))
				if off < k {
					d.see("All six examples still have a copy.")
				}
			}
			d.see("backup.")
			if !ask[bool](d, "document.querySelector('.simresult .led').classList.contains('bad')") {
				t.Fatal("the simulator promised protection")
			}
		}
		d.tap("Change disks")
	}
}

func TestPaperScreens(t *testing.T) {
	t.Parallel()
	s := storageSite(t, "blank")
	d := s.diskSetup()
	d.startLayout()
	d.fill("Disk passphrase", "ten words on paper")
	d.fill("Repeat the passphrase", "different")
	d.tap("Show the recovery key")
	d.see("The passphrases do not match.")
	d.notSee("Check my paper")
	d.fill("Disk passphrase", "ten words on paper")
	d.fill("Repeat the passphrase", "ten words on paper")
	d.tap("Show the recovery key")
	d.checkPaper(true)
	d.see("You cannot undo this.")
	d.tap("Cancel")
	d.see("New layout")
	if ask[bool](d, "JSON.stringify([localStorage,sessionStorage,history.state,location.href]).includes('ten words on paper')") {
		t.Fatal("persisted a secret")
	}
	s.storage.want(t, "", 0, "")
}

func TestEraseGesture(t *testing.T) {
	t.Parallel()
	for _, method := range []string{"keyboard", "drag", "accessible", "cancel", "stale", "offline"} {
		t.Run(method, func(t *testing.T) {
			t.Parallel()
			s := storageSite(t, "blank")
			d := s.diskSetup()
			d.startLayout()
			d.fill("Disk passphrase", "ten words on paper")
			d.fill("Repeat the passphrase", "ten words on paper")
			d.tap("Show the recovery key")
			d.checkPaper(false)
			d.tap("Check the owner")
			d.see("Check the disk labels", "Erase only these disks", "D001", "D002", "You cannot undo this.")
			d.notSee("D003")
			d.js("document.querySelector('input[type=range]').focus()")
			d.keys(kb.Enter)
			d.dragErase(.95, .95)
			d.dragErase(.07, .43)
			s.storage.want(t, "", 0, "")
			switch method {
			case "cancel":
				d.tap("Cancel")
				d.see("New layout")
				s.storage.want(t, "", 0, "")
				return
			case "offline":
				d.js("window.dispatchEvent(new Event('offline'))")
				d.see("Cannot reach the server")
				d.notSee("Erase only these disks")
				s.storage.want(t, "", 0, "")
				return
			case "stale":
				s.storage.swap()
				d.dragErase(.07, .98)
				d.see("Check the disks again")
				d.notSee("Operation complete")
				s.storage.want(t, "", 0, "")
				return
			case "keyboard":
				d.js("document.querySelector('input[type=range]').focus()")
				d.keys(kb.End, kb.Enter)
			case "drag":
				d.dragErase(.07, .98)
			case "accessible":
				d.tap("Confirm without dragging")
				d.see("You cannot undo this.")
				d.click("input[name=consent]")
				d.tap("Erase and start")
			}
			d.see("Operation complete")
			s.storage.want(t, "create", 1, "")
		})
	}
}

// This replaces the privileged helper. Sign-in, planning requests, paper
// generation, authorization and the single-use tokens use the real panel.
type storageFixture struct {
	mu                    sync.Mutex
	inv                   storage.Inventory
	summary               *storage.Summary
	warnings              []string
	job                   *storage.Receipt
	plans                 map[string]storage.Intent
	writes                int
	action, folders       string
	hold                  bool
	inspect               func(*storageFixture)
	inspections, rechecks int
	formatOutcome         string
}

func storageSite(t *testing.T, kind string) *site {
	t.Helper()
	s := newSite(t)
	f := &s.storage
	f.inv = storage.Inventory{Revision: "before", BootID: "test"}
	f.plans = map[string]storage.Intent{}
	f.summary = &storage.Summary{Actions: []string{"keep", "create", "preview", "restore", "migrate"}}
	for i := 1; i <= 4; i++ {
		id := fmt.Sprintf("D%03d", i)
		d := storage.Disk{ID: "disk-" + id, Number: i, Label: id, Physical: "parent-" + id, Size: 12 * tb, State: "blank"}
		switch kind {
		case "encrypted":
			if i > 2 {
				continue
			}
			d.State, d.Format = "encrypted", "crypto_LUKS"
		case "migration":
			if i == 1 {
				d.State, d.Format = "kept", "ext4"
			}
		case "partition":
			if i > 2 {
				continue
			}
			d.Physical = "same"
			d.Partition = i + 2
		case "kept", "collision":
			if i > 1 {
				continue
			}
			d.State, d.Format = "kept", "ext4"
			if kind == "collision" {
				f.warnings = []string{"collision"}
			}
		case "unknown":
			if i > 2 {
				continue
			}
			d.State, d.Format = "unknown", "ZFS"
			if i == 2 {
				d.State, d.Format = "excluded", ""
			}
		case "managed":
			if i <= 2 {
				d.State = "managed"
			}
			f.summary = &storage.Summary{Managed: true, Paper: true, Verified: true, Copies: 2, Used: 3 * tb, Free: 8 * tb, Actions: []string{"add", "replace", "convert", "check", "passphrase", "recovery", "reveal", "testpaper"}}
		}
		f.inv.Disks = append(f.inv.Disks, d)
	}
	return s
}

func (f *storageFixture) run(_ context.Context, r storage.Request) (storage.Result, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	switch r.Op {
	case "scan":
		return storage.Result{Inventory: f.inv, Job: f.job, Summary: f.summary}, nil
	case "reveal":
		if string(r.Secret) != "secret of disks" {
			return storage.Result{Error: "wrong_secret"}, nil
		}
		return storage.Result{Groups: strings.Fields(strings.Repeat("054288 ", 8))}, nil
	case "testpaper":
		if string(r.Secret) != "secret of disks" || r.Index < 1 || r.Index > 8 || string(r.Paper) != "054288" {
			return storage.Result{Error: "invalid_group"}, nil
		}
		return storage.Result{}, nil
	case "preview":
		if f.inspect != nil {
			if r.Intent.Revision != f.inv.Revision || !slices.Equal(r.Intent.IDs, []string{"disk-D003"}) || len(r.Secret) > 0 {
				return storage.Result{Error: "stale"}, nil
			}
			f.inspections++
			f.inv.Disks = slices.Clone(f.inv.Disks)
			f.inv.Revision = "after-inspection"
			f.inv.Disks[2].State, f.inv.Disks[2].Reason = "blank", "candidate"
			f.inspect(f)
			return storage.Result{Preview: &storage.PreviewResult{Format: "blank"}}, nil
		}
		if len(r.Intent.IDs) == 2 && string(r.Secret) != "secret of disks" {
			return storage.Result{Error: "wrong_secret"}, nil
		}
		preview := &storage.PreviewResult{Format: "ext4", Warnings: f.warnings, Folders: []storage.Folder{{ID: "folder-id", Name: "<b>Trips</b>"}, {ID: "other-id", Name: "Other files"}}}
		if len(r.Intent.IDs) == 2 {
			preview.Restore = &storage.RestoreReview{Owner: "previous", At: clock.Add(-time.Hour), Members: 2}
			preview.Features = []string{"restore"}
		}
		return storage.Result{Preview: preview}, nil
	case "plan":
		if r.Intent.Revision != f.inv.Revision {
			return storage.Result{Error: "stale"}, nil
		}
		p := &storage.Plan{ID: strings.Repeat("A", 25) + string(rune(65+len(f.plans))), Intent: r.Intent, Actor: r.Actor, Expires: clock.Add(15 * time.Minute)}
		for _, d := range f.inv.Disks {
			if slices.Contains(r.Intent.IDs, d.ID) {
				p.Disks = append(p.Disks, d)
			}
		}
		f.plans[p.ID] = p.Intent
		return storage.Result{Plan: p}, nil
	case "confirm":
		in := f.plans[r.ID]
		if in.Revision != f.inv.Revision {
			return storage.Result{Error: "stale"}, nil
		}
		if in.Action == "create" && (!r.Slide || string(r.Secret) != "ten words on paper" || len(r.Paper) != 48 || strings.Join(in.IDs, ",") != "disk-D001,disk-D002" || in.Copies != 2) {
			return storage.Result{Error: "bad_request"}, nil
		}
		if in.Action == "passphrase" && (string(r.Secret) != "old passphrase" || string(r.Next) != " new passphrase e\u0301 ") {
			return storage.Result{Error: "wrong_secret"}, nil
		}
		f.writes++
		f.action, f.folders = in.Action, strings.Join(in.Folders, ",")
		phase := "complete"
		if f.hold {
			phase = "running"
		}
		f.job = &storage.Receipt{ID: r.ID, Action: in.Action, Phase: phase, Progress: 45, At: clock}
		return storage.Result{Job: f.job}, nil
	case "resume":
		if f.job == nil || r.ID != f.job.ID || !r.Slide || r.Intent.Revision != f.inv.Revision || string(r.Secret) != "original disk phrase" {
			return storage.Result{Error: "stale"}, nil
		}
		if f.job.Action == "recovery" && string(r.Next) != strings.Repeat("054288", 8) || f.job.Action == "passphrase" && string(r.Next) != " replacement e\u0301 phrase " {
			return storage.Result{Error: "wrong_secret"}, nil
		}
		f.action, f.writes = f.job.Action, f.writes+1
		f.job = &storage.Receipt{ID: r.ID, Action: f.job.Action, Phase: "running", Step: "verify", Progress: 51, At: clock}
		return storage.Result{Job: f.job}, nil
	case "recheck":
		f.rechecks++
		if r.Inspect {
			f.inspections++
			if f.job == nil || r.ID != f.job.ID || r.Slide || len(r.Secret)+len(r.Next)+len(r.Paper) != 0 {
				return storage.Result{Error: "bad_request"}, nil
			}
			result := *f.job
			switch f.formatOutcome {
			case "empty":
				result.Phase = "failed"
				f.job = &result
			case "other-job":
				result.ID = strings.Repeat("D", 26)
				result.Phase = "failed"
			}
			return storage.Result{Job: &result}, nil
		}
		fallthrough
	case "job":
		if f.job != nil && r.ID == f.job.ID {
			return storage.Result{Job: f.job}, nil
		}
	}
	return storage.Result{Error: "bad_request"}, nil
}

func (f *storageFixture) swap() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.inv.Revision = "different"
	f.inv.Disks = slices.Clone(f.inv.Disks)
	f.inv.Disks[0].Label = "NEW1"
}

func (f *storageFixture) want(t *testing.T, action string, n int, folders string) {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.writes != n || f.action != action || f.folders != folders {
		t.Fatalf("helper received %d writes for %q with folders %q", f.writes, f.action, f.folders)
	}
}

func (s *site) diskSetup() *device {
	s.t.Helper()
	d := s.home(still)
	d.see(allGood)
	d.tap("Server")
	d.open("Disks")
	d.see("Disk setup")
	d.tap("Disk setup")
	d.see("Check the disks again", "D001")
	return d
}

func (d *device) startLayout() {
	d.t.Helper()
	d.tap("New layout")
	for _, label := range []string{"D001", "D002"} {
		d.click(fmt.Sprintf("//label[.//bdi[contains(text(),%q)]]", label))
	}
	d.tap("Compare layouts")
	d.see("Estimated usable space", "Two copies", "12 TB")
	d.tap("Use this layout")
	d.see("Disk passphrase")
}

func (d *device) checkPaper(wrong bool) {
	d.t.Helper()
	d.see("Write this key on paper")
	groups := ask[[]string](d, "[...document.querySelectorAll('.paper b')].map(e=>e.innerText)")
	if len(groups) != 8 {
		d.t.Fatal("wrong group count")
	}
	d.tap("Check my paper")
	d.see("Find this group on your paper.")
	n := ask[int](d, "Number(document.querySelector('input[name=group]').dataset.group)")
	if n < 1 || n > 8 {
		d.t.Fatal("missing group index")
	}
	for _, g := range groups {
		if len(g) != 6 || ask[bool](d, fmt.Sprintf("JSON.stringify([localStorage,sessionStorage,history.state,location.href,document.body.textContent]).includes(%q)", g)) {
			d.t.Fatal("invalid or visible paper group")
		}
	}
	label := fmt.Sprintf("Group %d", n)
	if wrong {
		d.fill(label, "123456")
		d.tap("Check the group")
		d.see("Check group")
		d.notSee("Erase only these disks")
	}
	d.fill(label, groups[n-1])
	d.tap("Check the group")
	d.see("Check the owner")
}

func (d *device) dragErase(start, end float64) {
	d.t.Helper()
	rect := ask[[]float64](d, `(()=>{let e=document.querySelector('input[type=range]');e.scrollIntoView({block:'center'});const r=e.getBoundingClientRect();return [r.left,r.top+r.height/2,r.width]})()`)
	x, y, to := rect[0]+start*rect[2], rect[1], rect[0]+end*rect[2]
	d.do(chromedp.MouseEvent(chromedp.MousePressed, x, y, chromedp.ButtonLeft, chromedp.ClickCount(1)),
		chromedp.MouseEvent(chromedp.MouseMoved, to, y, chromedp.ButtonLeft),
		chromedp.MouseEvent(chromedp.MouseReleased, to, y, chromedp.ButtonLeft, chromedp.ClickCount(1)))
}

func TestStorageChanges(t *testing.T) {
	for _, task := range []string{"Add a disk", "Replace a disk", "Change the layout", "Change the passphrase", "Check the files", "Make a new recovery key"} {
		t.Run(task, func(t *testing.T) {
			t.Parallel()
			s := storageSite(t, "managed")
			d := s.diskSetup()
			d.see("Last automatic check", "Last paper check")
			d.open(task)
			switch task {
			case "Add a disk", "Replace a disk":
				if task == "Replace a disk" {
					d.open("Replace Disk 2 · D002")
				}
				d.see("Keep Disk 1 · D001", "Shut down the server")
				d.tap("Check the new disk")
				d.open("Disk 3 · D003")
				d.see("Open a file from a separate backup")
				if !ask[bool](d, "document.querySelector('button.key').disabled") {
					t.Fatal("no separate backup check")
				}
				d.click("input[name=backup]")
				d.tap("Review changes")
				d.see("Current disk passphrase")
				d.fill("Current disk passphrase", "sample")
				d.tap("Review changes")
				d.see("Erase only these disks", "D003", "Keep Disk 1 · D001")
				if task == "Replace a disk" {
					d.see("Replace Disk 2 · D002")
				}
				d.tap("Check the owner")
				d.see("Confirm without dragging")
			case "Change the layout":
				d.click("input[name=copies][value='1']")
				d.tap("Review changes")
				d.see("Reduce protection", "Open a file from a separate backup")
			case "Change the passphrase":
				d.see("Current disk passphrase", "New disk passphrase", "Repeat the passphrase")
			case "Check the files":
				d.see("Check the owner")
			case "Make a new recovery key":
				d.see("Current disk passphrase", "Show the recovery key")
			}
			d.tap("Cancel")
			d.see("Disk setup", "Check the disks again")
			s.storage.want(t, "", 0, "")
		})
	}
}

func TestStorageJobScreens(t *testing.T) {
	t.Parallel()
	s := storageSite(t, "managed")
	s.storage.hold = true
	d := s.diskSetup()
	d.open("Check the files")
	d.tap("Check the owner")
	d.see("Check the disk labels")
	d.js(`const request=window.fetch;window.fetch=async(url,opts)=>{const r=await request(url,opts);if(url==='/api/storage/confirm')throw Error('connection lost');return r}`)
	d.tap("Check now")
	d.see("Operation in progress", "45 %", "Check progress")
	d.do(chromedp.Reload())
	d.see("Operation in progress", "45 %")
	s.storage.mu.Lock()
	s.storage.job = &storage.Receipt{ID: s.storage.job.ID, Action: "check", Phase: "needs_review", Step: "verify", Problem: "interrupted", At: clock}
	s.storage.mu.Unlock()
	d.tap("Check progress")
	d.see("Check the last step")
	d.notSee("Operation complete")
	d.notSee("New layout")
	s.storage.want(t, "check", 1, "")
}

func (d *device) storageWidths() {
	d.t.Helper()
	for _, scheme := range []string{"dark", "light"} {
		for _, width := range []int64{320, 390, 820, 1100, 1440} {
			d.do(theme(scheme), size(width, 800))
			d.rests()
			if !ask[bool](d, "("+layout+")===''") {
				d.t.Fatalf("layout failure at %d in %s mode", width, scheme)
			}
		}
	}
	d.do(still, size(390, 844))
	// Let the browser apply the mobile breakpoint before a pointer gesture.
	d.js("new Promise(done => requestAnimationFrame(() => requestAnimationFrame(done)))")
	d.rests()
}

func TestStorageSizes(t *testing.T) {
	t.Parallel()
	s := storageSite(t, "blank")
	s.storage.inv.Disks[0].Label = strings.Repeat("LongLabel", 10) + "D001"
	d := s.diskSetup()

	d.storageWidths()
	d.tap("New layout")
	d.storageWidths()
	d.click("//label[.//bdi[contains(text(),'D001')]]")
	d.tap("Compare layouts")
	d.storageWidths()
	d.tap("Use this layout")
	d.see("Disk passphrase")
	d.storageWidths()
	d.fill("Disk passphrase", "ten words on paper")
	d.fill("Repeat the passphrase", "ten words on paper")
	d.tap("Show the recovery key")
	d.see("Write this key on paper")
	d.storageWidths()
	d.checkPaper(false)
	d.tap("Check the owner")
	d.see("Confirm without dragging")
	d.storageWidths()
}

// Advance only the creation time for the signed-in session. Viewing pages
// must not renew the password or passkey check.
func expireStorageSession(t *testing.T, s *site) {
	t.Helper()
	db, err := sql.Open("sqlite", filepath.Join(filepath.Dir(s.socket), "panel.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err = db.Exec("UPDATE session SET created=created-960"); err != nil {
		t.Fatal(err)
	}
}

func TestStorageOwnerCheck(t *testing.T) {
	for _, how := range []string{"password", "passkey", "reset"} {
		t.Run(how, func(t *testing.T) {
			t.Parallel()
			s := storageSite(t, "kept")
			var d *device
			if how == "passkey" {
				s.withOwner("Alex")
				s.address.is(ready(domain))
				s.url = strings.Replace(s.url, "localhost", domain, 1)
				d = onPhone(s)
				d.see("Turn it on")
				d.openPasskeyForm()
				d.fill("Password", "correct horse")
				d.tap("Add this device")
				d.wait("passkey missing", noTray)
				d.js("location.hash='server/storage'")
				d.see("D001")
			} else {
				d = s.diskSetup()
			}
			d.open("Review Disk 1 · D001")
			d.tap("Review changes")
			d.see("Check the owner")
			expireStorageSession(t, s)
			d.tap("Check the owner")
			d.see("Confirm your identity again")
			switch how {
			case "passkey":
				d.tap("Sign in with this device")
			case "password":
				d.fill("Password for the panel", "wrong")
				d.tap("Check the owner")
				d.see("This password is not correct.")
				d.fill("Password for the panel", "correct horse")
				d.tap("Check the owner")
			case "reset":
				if _, err := s.store.ResetOwner(t.Context(), s.code(), "different password"); err != nil {
					t.Fatal(err)
				}
				d.fill("Password for the panel", "correct horse")
				d.tap("Check the owner")
				d.see("I forgot the password")
				d.notSee("D001")
				s.storage.want(t, "", 0, "")
				return
			}
			d.see("Check the disk labels")
			d.tap("Keep the files")
			d.see("Operation complete")
			s.storage.want(t, "keep", 1, "")
		})
	}
}

func TestStoragePaperPrivacy(t *testing.T) {
	t.Parallel()
	s := storageSite(t, "managed")
	d := s.diskSetup()
	d.open("Test the paper")
	d.see("Find this group")
	n := ask[int](d, "+document.querySelector('input[name=group]').dataset.group")
	d.fill("Password for the panel", "correct horse")
	d.fill("Current disk passphrase", "secret of disks")
	d.fill(fmt.Sprintf("Group %d", n), "054288")
	d.tap("Test the paper")
	d.see(fmt.Sprintf("Group %d matches", n))
	d.tap("See disk settings")
	d.open("Show the recovery key")
	d.fill("Password for the panel", "correct horse")
	d.fill("Current disk passphrase", "secret of disks")
	d.tap("Show the recovery key")
	d.see("Current recovery key", "Hide the key")
	d.js(hide)
	if ask[bool](d, "JSON.stringify([localStorage,sessionStorage,history.state,location.href,document.body.textContent]).includes('054288')") {
		t.Fatal("key on a hidden page")
	}
	d.js(show)
	d.see("Check the disks again", "D001")
}

func TestStoragePartition(t *testing.T) {
	t.Parallel()
	d := storageSite(t, "partition").diskSetup()
	d.tap("New layout")
	d.click("//label[.//bdi[contains(text(),'D001')]]")
	d.see("Partition 3", "Check the partition number.")
	d.click("//label[.//bdi[contains(text(),'D002')]]")
	d.see("Choose only one partition on each physical disk.")
	if !ask[bool](d, "document.querySelector('button.key').disabled") {
		t.Fatal("two partitions counted as separate disks")
	}
}

func TestStorageKeyBytes(t *testing.T) {
	t.Parallel()
	s := storageSite(t, "managed")
	d := s.diskSetup()
	d.open("Change the passphrase")
	d.fill("Current disk passphrase", "old passphrase")
	// Keyboard emulation can compose this text before it reaches the fields.
	d.js(`for (const n of ['next','repeat']) document.querySelector('input[name='+n+']').value=' new passphrase e\u0301 '`)
	d.tap("Review changes")
	d.see("Check the changes")
	d.tap("Check the owner")
	d.see("Check the disk labels")
	d.js("document.querySelector('input[type=range]').focus()")
	d.keys(kb.End, kb.Enter)
	d.see("Operation complete")
	s.storage.want(t, "passphrase", 1, "")
}

func TestStorageMigrationScreen(t *testing.T) {
	t.Parallel()
	s := storageSite(t, "migration")
	d := s.diskSetup()
	d.open("Review Disk 1 · D001")
	d.tap("Move to encrypted storage")
	d.open("Disk 2 · D002")
	d.tap("Use this layout")
	d.see("Open a file from a separate backup")
	d.click("input[name=backup]")
	d.tap("Review changes")
	d.fill("Disk passphrase", "ten words on paper")
	d.fill("Repeat the passphrase", "ten words on paper")
	d.tap("Show the recovery key")
	d.checkPaper(false)
	d.see("Keep Disk 1 · D001", "D002")
	d.notSee("D003")
	d.tap("Cancel")
	s.storage.want(t, "", 0, "")
}

func TestStorageMissingDisk(t *testing.T) {
	t.Parallel()
	s := storageSite(t, "managed")
	s.locks.change("missing")
	s.storage.summary.Verified = false
	s.storage.summary.Members = []storage.Member{
		{ID: "disk-D001", Number: 1, Label: "D001"},
		{ID: "missing-2", Number: 2, Label: "D002", Missing: true},
	}
	s.storage.inv.Disks = slices.Delete(s.storage.inv.Disks, 1, 2)
	d := s.home(still)
	d.see("Disk 2 is missing")
	d.tap("Check disk setup and repairs")
	d.see("D002 is missing.", "KnurlOS cannot confirm all copies")
	d.open("Replace a disk")
	d.open("Replace Disk 2 · D002")
	d.see("Keep Disk 1 · D001", "Replace Disk 2 · D002", "Disk 2 · D002 is missing", "Leave all remaining disks connected.")
	d.notSee("Replace only")
	d.tap("Cancel")
	d.tap("Finish later")
	d.see("Disk 2 is missing")
}

func TestStorageEncryptedMembers(t *testing.T) {
	t.Parallel()
	s := storageSite(t, "encrypted")
	d := s.diskSetup()
	d.open("Review Disk 1 · D001")
	d.see("Unlock for a preview")
	d.click("//label[.//bdi[contains(text(),'D002')]]")
	d.fill("Current disk passphrase", "secret of disks")
	d.tap("Preview the files")
	d.see("<b>Trips</b>", "D001", "D002")
	d.notSee("Review a new layout")
	d.notSee("Review changes")
	d.tap("Restore settings")
	d.see("Previous owner", "previous", "Current owner", "alex")
	d.tap("Review changes")
	d.fill("Current disk passphrase", "secret of disks")
	d.tap("Review changes")
	d.see("Check the changes", "previous")
	d.tap("Check the owner")
	d.see("Check the disk labels")
	d.tap("Restore settings")
	d.see("Operation complete")
	s.storage.want(t, "restore", 1, "")
}

func TestStorageFocusLoss(t *testing.T) {
	t.Parallel()
	s := storageSite(t, "blank")
	d := s.diskSetup()
	d.startLayout()
	d.fill("Disk passphrase", "ten words on paper")
	d.fill("Repeat the passphrase", "ten words on paper")
	d.tap("Show the recovery key")
	d.see("Write this key on paper")
	d.js(hide)
	if ask[bool](d, "!!document.querySelector('.paper')") {
		t.Fatal("key on a hidden screen")
	}
	d.js(show)
	d.see("Check the disks again", "D001")
	d.notSee("Check my paper")
	s.storage.want(t, "", 0, "")
}

func TestStorageCareScreens(t *testing.T) {
	for _, tc := range []struct{ state, reason, expected string }{
		{"deferred", "asleep", "A disk sleeps"},
		{"failed", "damage", "Check a separate backup."},
		{"complete", "", "KnurlOS repaired 2 blocks"},
	} {
		t.Run(tc.state, func(t *testing.T) {
			t.Parallel()
			s := storageSite(t, "managed")
			c := &storage.CareReport{At: clock, Member: 2, State: tc.state, Problem: tc.reason}
			if tc.state == "complete" {
				c.File = "complete"
				c.Repaired = 2
				c.Self = "started"
				c.SelfAt = clock
				c.Recovery = "complete"
				c.KeyAt = clock
			}
			s.storage.summary.Care = c
			d := s.diskSetup()
			d.see(tc.expected, "Last paper check", "D002")
			if tc.state == "complete" {
				d.see("Disk self-test", "The disk started its test", "Test the paper")
			}
			d.notSee("Operation complete")
		})
	}
}

func TestStorageLayoutReduction(t *testing.T) {
	t.Parallel()
	s := storageSite(t, "managed")
	d := s.diskSetup()
	d.open("Change the layout")
	d.click("input[name=copies][value='1']")
	d.tap("Review changes")
	d.see("Reduce protection")
	d.click("input[name=backup]")
	d.tap("Review changes")
	d.see("Check the changes", "Reduce protection")
	d.tap("Check the owner")
	d.see("Check the disk labels", "Reduce protection", "Confirm without dragging")
	d.tap("Cancel")
	s.storage.want(t, "", 0, "")
}

func TestStorageRebuild(t *testing.T) {
	t.Parallel()
	s := storageSite(t, "managed")
	s.storage.summary.Actions = append(s.storage.summary.Actions, "rebuild")
	s.storage.summary.Verified = false
	s.storage.summary.Members = []storage.Member{
		{ID: "disk-D001", Number: 1, Label: "D001"},
		{ID: "disk-D002", Number: 2, Label: "D002"},
		{ID: "missing-3", Number: 3, Label: "D003", Missing: true},
	}
	s.storage.inv.Disks = s.storage.inv.Disks[:2]
	d := s.diskSetup()
	d.open("Repair on the remaining disks")
	d.see("Keep Disk 1 · D001", "Replace Disk 3 · D003")
	d.click("input[name=backup]")
	d.tap("Review changes")
	d.see("Current disk passphrase")
	d.tap("Cancel")
	s.storage.want(t, "", 0, "")
}

// Two tabs share the owner session, but each tab has its own review. If a
// job starts elsewhere before the final click, show its real receipt.
func TestStorageTwoTabs(t *testing.T) {
	t.Parallel()
	s := storageSite(t, "managed")
	s.storage.hold = true
	first := s.diskSetup()
	tab, end := chromedp.NewContext(first)
	defer end()
	second := &device{Context: tab, t: t, url: s.url}
	if err := chromedp.Listen(tab, second.listen); err != nil {
		t.Fatal(err)
	}
	defer func() {
		second.mu.Lock()
		defer second.mu.Unlock()
		if len(second.faults) != 0 {
			t.Error(second.faults)
		}
	}()
	second.do(inFront, size(390, 844), still, chromedp.Navigate(s.url+"#server/storage"))
	for _, d := range []*device{first, second} {
		d.see("Check the files")
		d.open("Check the files")
		d.tap("Check the owner")
		d.see("Check the disk labels")
	}
	first.tap("Check now")
	first.see("Operation in progress")
	second.tap("Check now")
	second.see("Operation in progress", "45 %")
	s.storage.want(t, "check", 1, "")
}

func TestStorageOfflinePage(t *testing.T) {
	t.Parallel()
	s := storageSite(t, "managed")
	s.withOwner("Alex")
	s.address.is(ready(domain))
	s.url = strings.Replace(s.url, "localhost", domain, 1)
	d := onPhone(s)
	d.wait("worker missing", "!!navigator.serviceWorker.controller")
	d.js("location.hash='server/storage'")
	d.see("Check the files")
	d.open("Change the passphrase")
	d.fill("Current disk passphrase", "test-only disk secret")
	if ask[bool](d, `(async()=>{for(const k of await caches.keys()){const c=await caches.open(k);if((await c.keys()).some(r=>new URL(r.url).pathname.startsWith('/api/')))return true}return false})()`) {
		t.Fatal("API response in the offline cache")
	}
	s.stopGate()
	d.do(chromedp.Reload())
	d.see("Cannot reach the server")
	d.notSee("D001")
	d.notSee("Disk setup")
	if ask[bool](d, "JSON.stringify([history.state,localStorage,sessionStorage,document.body.textContent]).includes('test-only disk secret')") {
		t.Fatal("secret in offline page")
	}
}

func spareSite(t *testing.T, fault string) *site {
	t.Helper()
	s := storageSite(t, "managed")
	f := &s.storage
	f.summary.Actions = append(f.summary.Actions, "preview")
	f.inv.Disks[2].State, f.inv.Disks[2].Reason = "unknown", "inspect"
	f.inv.Disks[3].State, f.inv.Disks[3].Reason = "unknown", "signature"
	f.inspect = func(f *storageFixture) {
		switch fault {
		case "new-target":
			f.inv.Disks[2].ID = "different-disk"
		case "same-parent":
			f.inv.Disks[2].Physical = f.inv.Disks[0].Physical
		case "target-joined":
			f.inv.Disks[2].State = "managed"
		case "source-changed":
			f.inv.Disks[1].ID = "other-source"
		case "source-gone":
			f.inv.Disks[1].State = "unknown"
		}
	}
	return s
}

func TestStorageSpareInspection(t *testing.T) {
	for _, task := range []string{"add", "replace", "single", "missing"} {
		t.Run(task, func(t *testing.T) {
			t.Parallel()
			s := spareSite(t, "")
			source := "disk-D002"
			if task == "single" {
				s.storage.summary.Copies = 1
				s.storage.inv.Disks[0].State = "excluded"
			}
			if task == "missing" {
				source = "missing-2"
				s.storage.inv.Disks[1].State = "excluded"
				s.storage.summary.Verified = false
				s.storage.summary.Members = []storage.Member{{ID: "disk-D001", Number: 1, Label: "D001"}, {ID: source, Number: 2, Label: "D002", Missing: true}}
			}
			d := s.diskSetup()
			if task == "add" {
				d.open("Add a disk")
				source = ""
			} else {
				d.open("Replace a disk")
				d.open("Replace Disk 2 · D002")
				d.notSee("Replace only")
				if task == "missing" {
					d.see("Disk 2 · D002 is missing", "Leave all remaining disks connected.")
				} else {
					d.see("Keep Disk 2 · D002 connected", "verifies the replacement")
					if task == "single" {
						d.see("only copy")
					}
				}
			}
			if task == "single" || task == "missing" {
				d.storageWidths()
			}
			d.tap("Check the new disk")
			d.see("Inspect Disk 3 · D003")
			if task == "single" {
				d.storageWidths()
			}
			d.notSee("Inspect Disk 4")
			s.storage.mu.Lock()
			n := s.storage.inspections
			s.storage.mu.Unlock()
			if n != 0 {
				t.Fatal("automatic inspection")
			}
			d.open("Inspect Disk 3 · D003")
			d.see("Is Disk 3 · D003 the new disk?", "Open a file from a separate backup")
			if task == "add" || task == "replace" {
				d.storageWidths()
			}
			d.click("input[name=backup]")
			d.tap("Review changes")
			d.see("Current disk passphrase")
			d.fill("Current disk passphrase", "original disk phrase")
			d.tap("Review changes")
			d.tap("Check the owner")
			d.see("Check the disk labels", "D003")
			if task == "replace" || task == "single" {
				d.see("Keep Disk 2 · D002 connected")
			}
			if task == "single" || task == "missing" {
				d.storageWidths()
			}
			d.dragErase(.07, .98)
			d.see("Operation complete")
			s.storage.mu.Lock()
			defer s.storage.mu.Unlock()
			in := s.storage.plans[s.storage.job.ID]
			if s.storage.inspections != 1 || s.storage.writes != 1 || in.Revision != "after-inspection" || in.Source != source || !slices.Equal(in.IDs, []string{"disk-D003"}) {
				t.Fatalf("unreviewed targets %+v", in)
			}
		})
	}
}

func TestStorageSpareChanged(t *testing.T) {
	for _, fault := range []string{"new-target", "target-joined", "source-changed", "source-gone", "same-parent", "at-confirm"} {
		t.Run(fault, func(t *testing.T) {
			t.Parallel()
			s := spareSite(t, fault)
			d := s.diskSetup()
			d.open("Replace a disk")
			d.open("Replace Disk 2 · D002")
			d.tap("Check the new disk")
			d.see("Inspect Disk 3 · D003")
			d.open("Inspect Disk 3 · D003")
			if fault == "at-confirm" {
				d.click("input[name=backup]")
				d.tap("Review changes")
				d.fill("Current disk passphrase", "original disk phrase")
				d.tap("Review changes")
				d.tap("Check the owner")
				d.see("Check the disk labels")
				// A contradictory reply must stop the write even with the same revision.
				s.storage.mu.Lock()
				s.storage.inv.Disks = slices.Clone(s.storage.inv.Disks)
				s.storage.inv.Disks[2].State = "managed"
				s.storage.mu.Unlock()
				d.dragErase(.07, .98)
			}
			d.see("Stop and check the disks", "Check the disks again")
			d.notSee("Open a file from a separate backup")
			s.storage.want(t, "", 0, "")
		})
	}
}

func interruptedKeys(t *testing.T, action, fault string) (*site, *device) {
	t.Helper()
	s := storageSite(t, "managed")
	s.storage.job = &storage.Receipt{ID: strings.Repeat("B", 26), Phase: "needs_review", Action: action, Problem: "interrupted", Step: "stage", Member: 2, At: clock}
	if fault == "missing" {
		s.storage.summary.Members = []storage.Member{{ID: "disk-D001", Label: "D001", Number: 1}, {ID: "missing-2", Label: "D002", Number: 2, Missing: true}}
		s.storage.inv.Disks[1].State = "excluded"
	}
	if fault == "unverified" {
		s.storage.summary.Verified = false
	}
	d := s.home(still)
	d.see(allGood)
	d.js("location.hash='server/storage'")
	d.see("Check the last step", "Check again")
	return s, d
}

func TestStorageInterruptedKeys(t *testing.T) {
	for _, tc := range []struct{ action, fault string }{
		{"passphrase", ""}, {"recovery", ""}, {"recovery", "invalid"}, {"passphrase", "cancel"}, {"recovery", "swap"}, {"passphrase", "wrong-owner"}, {"recovery", "lost"},
	} {
		name := tc.action
		if tc.fault != "" {
			name += "-" + tc.fault
		}
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s, d := interruptedKeys(t, tc.action, "")
			d.see("Finish the key change")
			if tc.fault == "" {
				d.storageWidths()
			}
			d.tap("Finish the key change")
			d.see("Original disk passphrase", "D001", "D002")
			if tc.fault == "" {
				d.storageWidths()
			}
			password := "correct horse"
			if tc.fault == "wrong-owner" {
				password = "wrong"
			}
			d.fill("Original disk passphrase", "original disk phrase")
			if tc.action == "passphrase" {
				d.see("Replacement disk passphrase", "Repeat the passphrase")
				d.js(`for (const n of ['next','repeat']) document.querySelector('input[name='+n+']').value=' replacement e\u0301 phrase '`)
			} else {
				replacement := strings.Repeat("054288 ", 8)
				if tc.fault == "invalid" {
					replacement = "054287" + replacement[6:]
				}
				d.fill("New recovery key on paper", replacement)
			}
			d.tap("Review changes")
			if tc.fault == "invalid" {
				d.see("Check group 1")
				d.notSee("Confirm without dragging")
				s.storage.want(t, "", 0, "")
				return
			}
			d.see("Password for the panel")
			if tc.fault == "" {
				d.storageWidths()
			}
			d.fill("Password for the panel", password)
			d.tap("Check the disk labels")
			d.see("Confirm without dragging", "D001", "D002", "Keep both keys")
			if tc.fault == "" {
				d.storageWidths()
			}
			if ask[bool](d, `!!document.querySelector('input[type=password]')||["original disk phrase","replacement e","054288","correct horse"].some(v=>JSON.stringify([history.state,localStorage,sessionStorage,location.href,document.body.textContent]).includes(v))`) {
				t.Fatal("secret persisted")
			}
			if tc.fault == "cancel" {
				d.tap("Cancel")
				d.see("Check the last step")
				s.storage.want(t, "", 0, "")
				return
			}
			d.dragErase(.95, .95)
			s.storage.want(t, "", 0, "")
			if tc.fault == "swap" {
				s.storage.swap()
			}
			if tc.fault == "lost" {
				d.js(`const send=window.fetch; window.fetch=async(url,opts)=>{const r=await send(url,opts);if(url==='/api/storage/resume')throw Error('offline');return r}`)
			}
			d.js("document.querySelector('input[type=range]').focus()")
			d.keys(kb.End, kb.Enter)
			switch tc.fault {
			case "swap":
				d.see("Stop and check the disks")
				s.storage.want(t, "", 0, "")
			case "wrong-owner":
				d.see("password is not correct")
				s.storage.want(t, "", 0, "")
				// The original owner session and receipt must still work after a
				// failed check. Only a new, explicit gesture can submit the retry.
				d.tap("Check the disks again")
				d.tap("Finish the key change")
				d.fill("Original disk passphrase", "original disk phrase")
				d.js(`for (const n of ['next','repeat']) document.querySelector('input[name='+n+']').value=' replacement e\u0301 phrase '`)
				d.tap("Review changes")
				d.fill("Password for the panel", "correct horse")
				d.tap("Check the disk labels")
				d.see("Confirm without dragging")
				d.tap("Confirm without dragging")
				d.click("input[name=consent]")
				d.tap("Finish the key change")
				fallthrough
			default:
				d.see("Operation in progress", "51 %")
				d.tap("Check progress")
				s.storage.want(t, tc.action, 1, "")
			}
		})
	}
}

func TestStorageInterruptedCheck(t *testing.T) {
	for _, fault := range []string{"missing", "unverified", "other-job"} {
		t.Run(fault, func(t *testing.T) {
			t.Parallel()
			action := "recovery"
			if fault == "other-job" {
				action = "create"
			}
			s, d := interruptedKeys(t, action, fault)
			d.notSee("Finish the key change")
			if fault == "unverified" {
				s.storage.mu.Lock()
				previous := *s.storage.summary
				previous.Verified = true
				s.storage.summary = &previous
				s.storage.mu.Unlock()
			}
			d.tap("Check again")
			if fault == "unverified" {
				d.see("Finish the key change")
			}
			d.wait("recheck did not finish", "!document.querySelector('[aria-busy]')")
			s.storage.mu.Lock()
			defer s.storage.mu.Unlock()
			if s.storage.writes != 0 || s.storage.rechecks != 1 {
				t.Fatal("expected one read-only recheck")
			}
		})
	}
}

// Inspecting a stopped first format is a separate owner action. A status
// check must neither inspect any disk nor make it available for another job.
func TestStorageFormatInspection(t *testing.T) {
	for _, outcome := range []string{"empty", "ambiguous", "cancel", "wrong-password", "other-job", "late-step", "other-action"} {
		t.Run(outcome, func(t *testing.T) {
			t.Parallel()
			s := storageSite(t, "blank")
			r := &storage.Receipt{ID: strings.Repeat("C", 26), Action: "create", Phase: "needs_review", Step: "format", Member: 2, Problem: "interrupted", At: clock}
			if outcome == "late-step" {
				r.Step = "filesystem"
			}
			if outcome == "other-action" {
				r.Action = "replace"
			}
			s.storage.job = r
			s.storage.formatOutcome = outcome
			d := s.home(still)
			d.see(allGood)
			d.js("location.hash='server/storage'")
			d.see("Check the last step", "Check again")
			const offer = "Check for an empty disk"
			if outcome == "late-step" || outcome == "other-action" {
				d.notSee(offer)
				return
			}
			d.see(offer)
			d.js(`window.checks=[];const send=window.fetch;window.fetch=async(url,opts)=>{
   if(url==="/api/storage/recheck"){
    const b=JSON.parse(opts.body)
    checks.push([b.id==="C".repeat(26),Object.keys(b).sort().join(),b.inspect===true,!!b.password])
   }
   return send(url,opts)
  }`)
			d.tap("Check again")
			d.wait("ordinary recheck", "checks.length===1&&!document.querySelector('[aria-busy]')")
			if !ask[bool](d, `JSON.stringify(checks[0])===JSON.stringify([true,'id',false,false])`) {
				t.Fatal("a normal read included inspection or approval")
			}
			d.tap(offer)
			d.see("first format", "before it wrote any data", "Password for the panel", "This check does not erase anything.")
			if outcome == "cancel" {
				d.tap("Cancel")
				d.see("Check the last step")
			} else {
				d.tap("Check without writing")
				d.see("Type the password first.")
				password := "correct horse"
				if outcome == "wrong-password" {
					password = "wrong"
				}
				d.fill("Password for the panel", password)
				if outcome == "empty" {
					d.storageWidths()
				}
				d.tap("Check without writing")
				d.wait("explicit inspection", "checks.length===2&&!document.querySelector('[aria-busy]')")
				if !ask[bool](d, `JSON.stringify(checks[1])===JSON.stringify([true,'id,inspect,password',true,true])`) {
					t.Fatal("wrong inspection request")
				}
				switch outcome {
				case "empty":
					d.see("Setup stopped", "Start a new review")
					d.notSee("New layout")
					d.tap("Start a new review")
					d.see("New layout")
				case "ambiguous":
					d.see("Check the last step", "Do not format the disks.", "Check again")
				case "other-job":
					d.see("Stop and check the disks")
				case "wrong-password":
					d.see("password is not correct")
				}
			}
			if outcome != "empty" {
				d.notSee("Start a new review")
				d.notSee("New layout")
			}
			d.notSee("Operation complete")
			s.storage.want(t, "", 0, "")
			want := 1
			if outcome == "cancel" || outcome == "wrong-password" {
				want = 0
			}
			s.storage.mu.Lock()
			defer s.storage.mu.Unlock()
			if s.storage.inspections != want || len(s.storage.plans) > 0 {
				t.Fatalf("inspections %d, plans %d", s.storage.inspections, len(s.storage.plans))
			}
		})
	}
}
