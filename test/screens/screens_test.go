package screens

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/chromedp/cdproto/input"
	"github.com/chromedp/cdproto/network"
	"github.com/chromedp/chromedp"
	"github.com/chromedp/chromedp/kb"
)

func wrong(code string) string {
	if code[0] == 'A' {
		return "B" + code[1:]
	}
	return "A" + code[1:]
}

func (d *device) signIn(name, password string) {
	d.t.Helper()
	d.see("I forgot the password")
	d.fill("Name", name)
	d.fill("Password", password)
	d.tap("Sign in")
}

func TestSetup(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	code := s.code()
	d := s.device()
	d.see("This is your server", "Setup code", "1 of 2")
	d.tap("Start")
	d.see("Type the code first.")
	d.fill("Setup code", wrong(code))
	d.tap("Start")
	d.see("That is not the code. Tries left: 9.")
	d.wantFocus("Setup code")
	d.fill("Setup code", strings.ToLower(strings.Replace(code, "-", "", 1)))
	d.tap("Start")
	d.see("Who are you?", "You are the owner.", "2 of 2")
	d.notSee("Tries left")

	d.tap("Create account")
	d.see("Type your name first.")
	d.fill("Your name", "João")
	d.fill("Password for the panel", "1234567")
	d.tap("Create account")
	d.see("Use 8 or more characters for the password.")
	d.wantFocus("Password for the panel")
	d.fill("Password for the panel", "correct horse")
	d.tap("Create account")
	d.see("Hello, João", "You are signed in.")

	d.do(chromedp.Reload())
	d.see("Hello, João")
	d.tap("Sign out")
	d.signIn("joão", "correct horse")
	d.see("Hello, João")
}

func TestSetupCodeDies(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	code := s.code()
	d := s.device()
	d.see("Setup code")
	d.fill("Setup code", code)
	d.tap("Start")
	d.see("Who are you?")
	d.do(chromedp.Reload()) // the page does not keep the code
	d.see("This is your server")
	d.fill("Setup code", code)
	d.tap("Start")
	d.see("Who are you?")
	code = s.code() // somebody typed `knurlos code` again
	d.fill("Your name", "João")
	d.fill("Password for the panel", "correct horse")
	d.tap("Create account")
	d.see("This is your server", "That is not the code. Tries left: 9.")
	d.wantFocus("Setup code")

	d.fill("Setup code", code)
	d.tap("Start")
	d.see("Who are you?")
	if name := ask[string](d, "document.querySelector('input').value"); name != "João" {
		t.Errorf("the typed name is gone: %q", name)
	}
	d.tap("Back")
	d.see("This is your server")
	d.notSee("Tries left")
}

func TestDoubleTapMakesOneOwner(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	d := s.device()
	d.see("Setup code")
	d.fill("Setup code", s.code())
	d.tap("Start")
	d.see("Who are you?")
	d.fill("Your name", "João")
	d.fill("Password for the panel", "correct horse")
	d.do(chromedp.DoubleClick(button("Create account")))
	d.see("Hello, João")
	time.Sleep(300 * time.Millisecond)
	d.see("Hello, João")
	if n := s.setups.Load(); n != 1 {
		t.Fatalf("%d requests", n)
	}
}

func TestSecondDeviceInTheSetup(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	code := s.code()
	a, b := s.device(), s.device()
	for _, d := range []*device{a, b} {
		d.see("Setup code")
		d.fill("Setup code", code)
		d.tap("Start")
		d.see("Who are you?")
		d.fill("Your name", "João")
		d.fill("Password for the panel", "correct horse")
	}
	a.tap("Create account")
	a.see("Hello, João")
	b.tap("Create account")
	b.see("This server already has an owner. Sign in with that account.", "I forgot the password")
	b.signIn("João", "correct horse")
	b.see("Hello, João")
}

func TestSignInWrongAndWait(t *testing.T) {
	t.Parallel()
	s := newSite(t).withOwner("João")
	d := s.device()
	d.see("Sign in")
	d.notSee("João")
	d.tap("Sign in")
	d.see("Type your name first.")
	d.fill("Name", "João")
	d.tap("Sign in")
	d.see("Type the password first.")
	for range 5 {
		d.fill("Password", "wrong horse")
		d.tap("Sign in")
		d.see("The name or the password is not correct.")
		d.wantFocus("Password")
	}
	d.fill("Password", "correct horse")
	d.tap("Sign in")
	d.see("Too many wrong tries. Wait 30 seconds, then try again.")
	d.see("Wait 29 seconds")
	s.later.Store(30)
	d.do(chromedp.Reload())
	d.signIn("João", "correct horse")
	d.see("Hello, João")
}

// The wait ends on the screen without a new page.
func TestWaitEnds(t *testing.T) {
	t.Parallel()
	s := newSite(t).withOwner("João")
	d := s.device()
	d.see("I forgot the password")
	d.js(`(() => { const old = fetch; window.fetch = async (u, o) => u == '/api/signin' && !window.again ?
		(window.again = 1, new Response('{"error":"wait","seconds":2}', {status: 429})) : old(u, o) })()`)
	d.signIn("João", "correct horse")
	d.see("Wait 2 seconds")
	d.see("Wait 1 second,")
	d.keys(kb.Enter)
	time.Sleep(1200 * time.Millisecond)
	d.notSee("Wait")
	d.tap("Sign in")
	d.see("Hello, João")
}

func TestAccentsInTwoForms(t *testing.T) {
	t.Parallel()
	s := newSite(t).withOwner("João")
	d := s.device()
	d.see("I forgot the password")
	// As a paste, because the test tool cannot type the accent alone.
	d.do(chromedp.Click(field("Name")), command(input.InsertText, input.InsertTextParams{Text: "  Joa\u0303o "}))
	d.fill("Password", "correct horse")
	d.tap("Sign in")
	d.see("Hello, João")
}

func TestNameIsText(t *testing.T) {
	t.Parallel()
	const name = `<img src=x onerror="document.title='bad'"> & "Zé" {n}`
	s := newSite(t).withOwner(name)
	d := s.device()
	d.signIn(name, "correct horse")
	d.see("Hello, " + name)
}

func TestForgottenPassword(t *testing.T) {
	t.Parallel()
	s := newSite(t).withOwner("João")
	other := s.device()
	other.signIn("João", "correct horse")
	other.see("Hello, João")

	d := s.device()
	d.see("I forgot the password")
	d.tap("I forgot the password")
	d.see("Get back in", "sudo knurlos code", "This signs out all your devices.")
	d.tap("Back")
	d.see("I forgot the password")
	d.tap("I forgot the password")
	d.see("Get back in")
	d.do(chromedp.NavigateBack())
	d.see("I forgot the password")
	d.tap("I forgot the password")
	d.see("Get back in")

	code := s.code()
	d.tap("Save the new password")
	d.see("Type the code first.")
	d.fill("Code", wrong(code))
	d.fill("New password", "short")
	d.tap("Save the new password")
	d.see("Use 8 or more characters for the password.")
	d.fill("New password", "new password")
	d.tap("Save the new password")
	d.see("That is not the code. Tries left: 9.")
	d.fill("Code", code)
	d.tap("Save the new password")
	d.see("Hello, João")

	other.tap("Sign out")
	other.signIn("João", "correct horse")
	other.see("The name or the password is not correct.")
}

// The other device was signed out by the new password. It reads this when somebody looks at it again.
func TestSignedOutByAnotherDevice(t *testing.T) {
	t.Parallel()
	s := newSite(t).withOwner("João")
	d := s.device()
	d.signIn("João", "correct horse")
	d.see("Hello, João")
	if _, err := s.store.ResetOwner(t.Context(), s.code(), "new password"); err != nil {
		t.Fatal(err)
	}
	d.js("document.dispatchEvent(new Event('visibilitychange'))")
	d.see("I forgot the password")
	d.notSee("Hello")
}

func TestBackKeyAfterSignOut(t *testing.T) {
	t.Parallel()
	s := newSite(t).withOwner("João")
	d := s.device()
	d.signIn("João", "correct horse")
	d.see("Hello, João")
	d.tap("Sign out")
	d.see("I forgot the password")
	d.do(chromedp.Navigate("about:blank"))
	d.js("setTimeout(() => history.back(), 20)") // the browser may take the page from its memory
	d.see("I forgot the password")
	d.notSee("Hello")
}

func TestNoConnection(t *testing.T) {
	t.Parallel()
	s := newSite(t).withOwner("João")
	d := s.device()
	d.signIn("João", "correct horse")
	d.see("Hello, João")
	guest := s.device()
	guest.see("I forgot the password")

	s.stopPanel()
	d.js("document.dispatchEvent(new Event('visibilitychange'))")
	d.see("The panel does not answer", "Try again in a minute.")
	d.notSee("You are signed in")
	guest.fill("Name", "João")
	guest.fill("Password", "correct horse")
	guest.tap("Sign in")
	guest.see("The panel does not answer")
	if name := ask[string](guest, "document.querySelector('input').value"); name != "João" {
		t.Error("the typed name is gone")
	}

	s.startPanel()
	d.tap("Try again")
	d.see("Hello, João")
	s.stopPanel()
	s.stopGate()
	d.tap("Sign out")
	d.see("Cannot reach the server", "Check that your device is in the home network.")
	d.notSee("You are signed in")
	d.tap("Try again")
	d.see("Cannot reach the server")
	guest.tap("Sign in")
	guest.see("Cannot reach the server")
}

// incomplete is a connection that loses one file of the panel.
var incomplete = command(network.SetBlockedURLs, network.SetBlockedURLsParams{
	URLPatterns: []*network.BlockPattern{{URLPattern: "https://localhost:*/a/*/signin.js", Block: true}},
})

// A part of the panel that does not arrive, or a slow network, must not leave
// an empty page.
func TestPageIsNeverEmpty(t *testing.T) {
	t.Parallel()
	d := newSite(t).withOwner("João").device(incomplete)
	d.see("Loading. If nothing happens, load this page again.")
	for range 100 {
		if ask[string](d, "getComputedStyle(document.querySelector('.loading')).opacity") == "1" {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("nobody can see the text")
}

func TestShowPassword(t *testing.T) {
	t.Parallel()
	d := newSite(t).withOwner("João").device()
	d.see("I forgot the password")
	d.fill("Password", "correct horse")
	kind := func() string { return ask[string](d, `document.querySelector('[autocomplete=current-password]').type`) }
	if kind() != "password" {
		t.Fatal("the password is visible")
	}
	d.tap("Show")
	d.see("Hide")
	if kind() != "text" {
		t.Fatal("the password stays hidden")
	}
	d.tap("Hide")
	if d.see("Show"); kind() != "password" {
		t.Fatal("the password stays visible")
	}
}

func TestPasswordManagers(t *testing.T) {
	t.Parallel()
	kinds := func(d *device) string {
		return ask[string](d, `[...document.querySelectorAll('input')].map(i => i.autocomplete + '/' + i.type).join(' ')`)
	}
	want := func(d *device, w string) {
		t.Helper()
		if got := kinds(d); got != w {
			t.Errorf("got %s, want %s", got, w)
		}
		// A phone must not change what a person types, for example a ' in a password.
		if ask[bool](d, `[...document.querySelectorAll('input')].some(i => i.getAttribute('autocorrect') != 'off')`) {
			t.Error("the phone can correct a field")
		}
	}
	s := newSite(t)
	d := s.device()
	d.see("Setup code")
	want(d, "one-time-code/text")
	d.fill("Setup code", s.code())
	d.tap("Start")
	d.see("Who are you?")
	want(d, "username/text new-password/password")
	s.withOwner("João")
	d.do(chromedp.Reload())
	d.see("I forgot the password")
	want(d, "username/text current-password/password")
	d.tap("I forgot the password")
	d.see("Get back in")
	want(d, "one-time-code/text new-password/password")
}

func TestKeyboardOnly(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	code := s.code()
	d := s.device()
	d.see("Setup code")
	d.wantFocus("This is your server")
	d.keys(kb.Tab)
	d.wantFocus("Setup code")
	d.keys(code, kb.Tab)
	d.wantFocus("Start")
	d.keys(kb.Enter)
	d.see("Who are you?")
	d.wantFocus("Who are you?")
	d.keys(kb.Tab, "João", kb.Tab)
	d.wantFocus("Password for the panel")
	d.keys("short", kb.Enter)
	d.see("Use 8 or more")
	d.wantFocus("Password for the panel")
	d.keys("correct horse", kb.Tab)
	d.wantFocus("Show")
	d.keys(kb.Tab)
	d.wantFocus("Create account")
	d.keys(" ")
	d.see("Hello, João")
	d.wantFocus("Hello, João")
	d.keys(kb.Tab)
	d.wantFocus("Sign out")
	if ring := ask[string](d, "getComputedStyle(document.activeElement).outlineStyle"); ring != "solid" {
		t.Errorf("nobody sees the focus: %q", ring)
	}
}

// What a screen reader needs: a name for each field and key, and the error as an alert.
func TestNamesForAScreenReader(t *testing.T) {
	t.Parallel()
	d := newSite(t).withOwner("João").device()
	d.see("I forgot the password")
	d.tap("Sign in")
	d.see("Type your name first.")
	got := ask[string](d, `(() => {
		const bad = [], all = s => [...document.querySelectorAll(s)];
		if (all('h1').length != 1 || all('main').length != 1) bad.push('one title, one main part');
		if (!document.documentElement.lang) bad.push('language');
		for (const e of all('input')) if (!e.labels[0]?.innerText) bad.push(e.outerHTML);
		for (const e of all('button')) if (!e.innerText.trim() && !e.ariaLabel) bad.push(e.outerHTML);
		for (const e of all('svg')) if (!e.closest('[aria-hidden=true]')) bad.push('picture');
		const line = document.querySelector('[role=alert]'), field = document.activeElement;
		if (line?.innerText != 'Type your name first.') bad.push('alert');
		if (field.ariaInvalid != 'true' || field.getAttribute('aria-describedby') != line?.id) bad.push('the field does not say what is wrong');
		return bad.join('; ')
	})()`)
	if got != "" {
		t.Fatal(got)
	}
}

func TestLessMotion(t *testing.T) {
	t.Parallel()
	s := newSite(t).withOwner("João")
	d := s.device(still)
	d.signIn("João", "wrong horse")
	d.see("not correct")
	if moving := ask[int](d, "document.getAnimations().filter(a => a.effect.getTiming().duration > 1).length"); moving != 0 {
		t.Errorf("%d things move", moving)
	}
	d.fill("Password", "correct horse")
	d.tap("Sign in")
	d.see("Hello, João")
}

func TestOldPageLoadsAgain(t *testing.T) {
	t.Parallel()
	d := newSite(t).withOwner("João").device()
	d.see("I forgot the password")
	d.js(`(() => { const s = document.createElement('script'); s.type = 'module'; s.src = '/a/000000000000/app.js'; window.old = 1; document.head.append(s) })()`)
	for range 100 {
		if !ask[bool](d, "!!window.old") {
			d.see("I forgot the password")
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("the page does not load again")
}

const layout = `(() => {
	const bad = [], wide = document.documentElement;
	if (wide.scrollWidth > innerWidth) bad.push('scrolls to the side: ' + wide.scrollWidth);
	for (const e of document.querySelectorAll('main *')) {
		if (e.closest('svg, .knob') || !e.checkVisibility()) continue;
		const r = e.getBoundingClientRect();
		if (r.right > innerWidth + .5 || r.left < -.5) bad.push('outside: ' + e.className + ' ' + e.innerText);
		if (e.matches('button, input') && r.height < 40) bad.push('too small: ' + r.height + ' ' + e.innerText);
		if (e.matches('button, h1, p, label, code') && e.scrollWidth > Math.ceil(r.width) + 1) bad.push('cut off: ' + e.innerText);
	}
	return bad.join('; ')
})()`

// Each screen, at five sizes, dark and light.
func TestSizes(t *testing.T) {
	long := "Wilhelmina " + strings.Repeat("W", 49) // 60 characters, the longest name
	screens := []struct {
		name string
		open func(t *testing.T) *device
	}{
		{"setup-code", func(t *testing.T) *device {
			s := newSite(t)
			code := s.code()
			d := s.device()
			d.see("Setup code")
			d.fill("Setup code", wrong(code))
			d.tap("Start")
			d.see("Tries left: 9")
			return d
		}},
		{"setup-you", func(t *testing.T) *device {
			s := newSite(t)
			d := s.device()
			d.see("Setup code")
			d.fill("Setup code", s.code())
			d.tap("Start")
			d.see("Who are you?")
			d.fill("Your name", "João")
			d.fill("Password for the panel", "short")
			d.tap("Create account")
			d.see("Use 8 or more")
			return d
		}},
		{"signin", func(t *testing.T) *device {
			d := newSite(t).withOwner("João").device()
			d.see("I forgot the password")
			return d
		}},
		{"signin-wait", func(t *testing.T) *device {
			s := newSite(t).withOwner("João")
			d := s.device()
			for range 5 {
				d.signIn("João", "wrong horse")
				d.see("not correct")
			}
			d.tap("Sign in")
			d.see("Too many wrong tries.")
			return d
		}},
		{"forgot", func(t *testing.T) *device {
			d := newSite(t).withOwner("João").device()
			d.see("I forgot the password")
			d.tap("I forgot the password")
			d.see("Get back in")
			return d
		}},
		{"hello", func(t *testing.T) *device {
			d := newSite(t).withOwner(long).device()
			d.signIn(long, "correct horse")
			d.see("Hello")
			return d
		}},
		{"down", func(t *testing.T) *device {
			s := newSite(t).withOwner("João")
			d := s.device()
			d.signIn("João", "correct horse")
			d.see("Hello, João")
			s.stopPanel()
			d.tap("Sign out")
			d.see("The panel does not answer")
			return d
		}},
		{"loading", func(t *testing.T) *device {
			d := newSite(t).device(incomplete)
			d.see("Loading.")
			return d
		}},
	}
	pictures := os.Getenv("PICTURES") // a folder, to look at the screens
	for _, screen := range screens {
		t.Run(screen.name, func(t *testing.T) {
			t.Parallel()
			d := screen.open(t)
			time.Sleep(700 * time.Millisecond) // the screws stop
			for _, light := range []string{"light", "dark"} {
				for _, px := range [][2]int64{{320, 568}, {390, 844}, {820, 1180}, {1100, 800}, {1440, 900}} {
					d.do(size(px[0], px[1]), theme(light))
					if bad := ask[string](d, layout); bad != "" {
						t.Errorf("%s, %d px: %s", light, px[0], bad)
					}
					if pictures != "" {
						time.Sleep(400 * time.Millisecond)
						b, err := chromedp.Run(d, chromedp.CaptureScreenshot())
						if err != nil {
							t.Fatal(err)
						}
						os.WriteFile(filepath.Join(pictures, fmt.Sprintf("%s-%s-%d.png", screen.name, light, px[0])), b, 0o644)
					}
				}
			}
		})
	}
}
