package screens

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/chromedp/chromedp"

	"github.com/tarikbc/KnurlOS/internal/address"
)

const domain = "nas.example.net"

// safeAddress is the part of the gate that makes the address. The real one is in
// test/address. Here the test says how far it is.
type safeAddress struct {
	settings channels
	mu       sync.Mutex
	status   address.Status
	err      error
	set      []address.Setting
	again    []bool
	left     []string
	asked    int
}

func (a *safeAddress) Status(context.Context) (address.Status, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.asked++
	return a.status, a.err
}

func (a *safeAddress) Set(_ context.Context, s address.Setting) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.err != nil {
		return a.err
	}
	a.set = append(a.set, s)
	a.status = address.Status{Domain: s.Domain, Reach: s.Reach, Private: a.status.Private, Network: a.status.Network, Step: "token"}
	return nil
}

func (a *safeAddress) Again(_ context.Context, take string) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.again = append(a.again, take == "confirmed")
	a.status.Problem, a.status.Next = "", time.Time{}
	return a.err
}

func (a *safeAddress) Stop(context.Context) ([]string, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.status = address.Status{Private: a.status.Private, Network: a.status.Network}
	return a.left, a.err
}

// is changes what the gate says from now on.
func (a *safeAddress) is(change func(s *address.Status)) {
	a.mu.Lock()
	defer a.mu.Unlock()
	change(&a.status)
}

func (a *safeAddress) refuses(err error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.err = err
}

func (a *safeAddress) tries() []bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return slices.Clone(a.again)
}

func inNetwork(s *address.Status) { s.Private, s.Network = true, "Tailscale" }

// ready is an address that works.
func ready(name string) func(s *address.Status) {
	return func(s *address.Status) {
		inNetwork(s)
		s.Domain, s.Reach, s.Step, s.Until = name, "private", "done", clock.Add(60*day)
	}
}

func stopped(problem string) func(s *address.Status) {
	return func(s *address.Status) {
		inNetwork(s)
		s.Domain, s.Reach, s.Step, s.Problem = domain, "private", "token", problem
	}
}

// addressOf opens the page of the address, as the owner does it.
func (s *site) addressOf(status func(s *address.Status), steps ...step) *device {
	s.t.Helper()
	s.address.is(status)
	d := s.home(steps...)
	d.see(allGood)
	d.tap("Server")
	d.see("Jobs")
	d.open("Safe address")
	d.wantPlace("#server/address")
	return d
}

func link(text string) string { return fmt.Sprintf(`//a[normalize-space()=%q]`, text) }

func (d *device) href(text string) string {
	d.t.Helper()
	return ask[string](d, fmt.Sprintf(`document.evaluate(%q, document, null, 9).singleNodeValue?.href ?? 'no link'`, link(text)))
}

// The whole way: the name, the token, the work of the server, and the new address.
func TestAddress(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	s.address.is(inNetwork)
	d := s.home()
	d.see(allGood)
	d.tap("Server")
	d.see("Safe address", "Not set")
	d.open("Safe address")
	d.see("1 of 3", "You need a domain at Cloudflare")

	for _, wrong := range []string{"nas", "my nas.example.net", "192.168.1.20"} {
		d.fill("Name for this server", wrong)
		d.tap("Continue")
		d.see("Type a full name, for example nas.your-name.com.")
		d.wantFocus("Name for this server")
	}
	d.fill("Name for this server", " https://NAS.Example.net/home ")
	d.see("At home and away", "Through Tailscale", "Only at home")
	d.tap("Continue")
	d.see("2 of 3", "Token from Cloudflare")
	if to := d.href("Open Cloudflare"); !strings.HasPrefix(to, "https://dash.cloudflare.com/profile/api-tokens?") || !strings.Contains(to, "dns") {
		t.Errorf("the link goes to %s", to)
	}

	// Back keeps what the owner typed.
	d.tap("Back")
	d.see("1 of 3")
	if got := ask[string](d, "document.querySelector('input[name=domain]').value"); got != domain {
		t.Errorf("the field says %q", got)
	}
	d.tap("Continue")
	d.see("2 of 3")

	d.fill("Token from Cloudflare", "secret-4711")
	d.fill("Password for the panel", "wrong horse")
	d.tap("Make the address")
	d.see("This password is not correct.")
	d.wantFocus("Password for the panel")
	d.fill("Password for the panel", "correct horse")
	d.tap("Make the address")
	d.see("3 of 3", "The server makes "+domain, "You can close this page.")
	if want := (address.Setting{Domain: domain, Token: "secret-4711", Reach: "private"}); !slices.Equal(s.address.set, []address.Setting{want}) {
		t.Errorf("the gate got %+v", s.address.set)
	}

	if ask[bool](d, `document.documentElement.outerHTML.includes('secret-4711') || [...document.querySelectorAll('input')].some(e => e.value)`) {
		t.Error("the token is still in the page")
	}

	// The page follows the work at once, and not only each 10 seconds.
	now := `[...document.querySelectorAll('.doing .row')].map(e => e.classList[1]).join(' ')`
	d.wait("the first step", now+" == 'now later later later later'")
	s.address.is(func(s *address.Status) { s.Step = "proof" })
	d.wait("the page is slow", now+" == 'done done done now later'")
	d.do(chromedp.Reload())
	d.see("3 of 3")
	d.wait("a reload loses the step", now+" == 'done done done now later'")
	s.address.is(ready(domain))
	d.see(domain+" is ready.", "You sign in there one time.")
	if to, want := d.href("Open the safe address"), strings.Replace(s.url, "localhost", domain, 1); to != want {
		t.Errorf("the key goes to %s, want %s", to, want)
	}
	d.see("home."+domain, "1 March")

	// There it is home: nothing to test and nothing to open.
	d.do(chromedp.Navigate(strings.Replace(s.url, "localhost", domain, 1)))
	d.signIn("Alex", "correct horse")
	d.see(allGood)
	d.tap("Server")
	d.see(domain)
	d.open("Safe address")
	d.see("Certificate")
	d.notSee("Open the safe address")
	d.notSee("is ready")
}

// The gate says no, or does not answer. The owner does not type all again.
func TestAddressNotTaken(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	d := s.addressOf(inNetwork)
	d.fill("Name for this server", domain)
	d.tap("Continue")
	d.fill("Token from Cloudflare", "secret-4711")
	d.fill("Password for the panel", "correct horse")
	for _, c := range []struct {
		err  error
		says string
	}{
		{address.ErrToken, "This is not a token."}, {address.ErrReach, "The private network is off on the server now."},
		{errors.New("no gate"), "The part of the server that makes the address does not answer."},
	} {
		s.address.refuses(c.err)
		d.tap("Make the address")
		d.see(c.says)
	}
	s.address.refuses(nil)
	d.tap("Make the address")
	d.see("The server makes " + domain)
}

// Without Meshnet or Tailscale there is nothing to choose.
func TestAddressOnlyAtHome(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	d := s.addressOf(func(*address.Status) {})
	d.see("This address works at home.")
	d.notSee("At home and away")
	d.fill("Name for this server", domain)
	d.tap("Continue")
	d.fill("Token from Cloudflare", "secret-4711")
	d.fill("Password for the panel", "correct horse")
	d.tap("Make the address")
	d.see("The server makes " + domain)
	if s.address.set[0].Reach != "home" {
		t.Errorf("%+v", s.address.set)
	}
}

func TestAddressProblems(t *testing.T) {
	t.Parallel()
	const change, stop = "Change the name", "Stop using this address"
	for _, c := range []struct {
		problem, says, key string
		change             func(s *address.Status)
	}{
		{"token_wrong", "Cloudflare does not know this token.", "Use another token", nil},
		{"token_weak", "It needs two: Zone Read and DNS Edit.", "Use another token", nil},
		{"zone_missing", "This token is not for " + domain + ".", "Use another token", nil},
		{"name_taken", "It points to old.example.org now.", "Point it to this server", func(s *address.Status) {
			s.To = "old.example.org"
			s.Revision = "confirmed"
			s.Conflicts = []string{"nas.example.net CNAME old.example.org", "home.nas.example.net A 203.0.113.17"}
		}},
		{"dns_refused", "Cloudflare said no: <b>Record quota", "Try again", func(s *address.Status) { s.Detail = "<b>Record quota" }},
		{"no_internet", "The server tries again 11:24.", "Try again", func(s *address.Status) { s.Next = clock.Add(time.Hour) }},
		{"acme_down", "Let's Encrypt does not answer.", "Try again", nil},
		{"limit", "The server tries again tomorrow, 10:24.", "", func(s *address.Status) { s.Next = clock.Add(day) }},
	} {
		t.Run(c.problem, func(t *testing.T) {
			t.Parallel()
			s := newSite(t)
			d := s.addressOf(func(s *address.Status) {
				stopped(c.problem)(s)
				if c.change != nil {
					c.change(s)
				}
			})
			d.see(c.says, "The old address still works.", change, stop)
			if got := ask[string](d, `[...document.querySelectorAll('.screen .key')].map(e => e.innerText).join('|')`); got != c.key {
				t.Errorf("the keys are %q, want %q", got, c.key)
			}
			switch c.key {
			case "Use another token":
				d.tap(c.key)
				d.see("2 of 3", "Token from Cloudflare")
				d.tap("Back")
				d.see(c.says)
			case "":
			default:
				if c.problem == "name_taken" {
					d.see("nas.example.net CNAME old.example.org", "home.nas.example.net A 203.0.113.17")
					d.fill("Password for the panel", "correct horse")
				}
				d.tap(c.key)
				d.see("The server makes " + domain)
				if got := s.address.tries(); !slices.Equal(got, []bool{c.problem == "name_taken"}) {
					t.Errorf("the gate got %v", got)
				}
			}
		})
	}
}

func TestAddressOtherName(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	d := s.addressOf(stopped("zone_missing"))
	d.tap("Change the name")
	d.see("1 of 3")
	d.fill("Name for this server", "box.example.net")
	d.tap("Continue")
	d.see("2 of 3")
	d.tap("Back")
	d.see("1 of 3")
	d.tap("Back")
	d.see("This token is not for " + domain)
}

// The address is ready, but this browser does not get there.
func TestAddressFromHere(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name, domain string
		sees         []string
	}{
		{"the router hides it", "hidden.example.net", []string{"this browser cannot find it", "DNS rebind protection", "If Tailscale is off on this device", "Allow hidden.example.net there"}},
		{"the device is not in the network", "away.example.net", []string{"this device is not in Tailscale", "home.away.example.net also works"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			s := newSite(t)
			d := s.addressOf(ready(c.domain))
			d.see(c.sees...)
			d.notSee("Open the safe address")
			// No green light beside a problem.
			if got := ask[string](d, lights); got != "warn" {
				t.Errorf("the lights are %q", got)
			}
			s.address.is(ready(domain)) // now the browser finds it
			d.tap("Test again")
			d.see(domain + " is ready.")
		})
	}
}

func TestAddressStops(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	s.address.left = []string{"home." + domain}
	d := s.addressOf(ready(domain))
	d.see(domain + " is ready.")
	d.tap("Stop using this address")
	d.see("opens only at its old address")
	d.tap("Back")
	d.see("Certificate")
	d.tap("Stop using this address")
	d.fill("Password for the panel", "wrong horse")
	d.tap("Stop using this address")
	d.see("This password is not correct.")
	d.fill("Password for the panel", "correct horse")
	d.tap("Stop using this address")
	d.see("Delete these names at Cloudflare", "home."+domain)
	d.tap("Back")
	d.see("1 of 3")
	d.tap("Back")
	d.see("Not set")
}

// The answers of the server come all the time. They must not take away what the owner types.
func TestAddressKeepsWhatYouType(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	d := s.addressOf(inNetwork)
	d.fill("Name for this server", domain)
	d.click(`//label[contains(., "Only at home")]`)
	seen := s.looks.Load()
	for end := time.Now().Add(14 * time.Second); s.looks.Load() == seen; time.Sleep(50 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("no new answer")
		}
	}
	time.Sleep(200 * time.Millisecond)
	d.tap("Continue")
	d.fill("Token from Cloudflare", "secret-4711")
	d.fill("Password for the panel", "correct horse")
	d.tap("Make the address")
	d.see("The server makes " + domain)
	if got := s.address.set[0]; got.Domain != domain || got.Reach != "home" {
		t.Errorf("%+v", got)
	}
}

func TestAddressOnHome(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	s.address.is(ready(domain))
	s.address.is(func(s *address.Status) { s.Lost = "network" })
	d := s.home()
	d.see("The safe address does not work now", "Tailscale is off on the server.")
	d.tap("See the address")
	d.wantPlace("#server/address")
	d.see("Tailscale is off on the server.", "Stop using this address")
	if n := strings.Count(d.text(), "The safe address does not work now"); n != 1 {
		t.Errorf("the page says it %d times", n)
	}
	d.notSee("is ready")
	d.tap("Back")
	d.see("The safe address does not work now")
}

func TestAddressCannotRenew(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	d := s.addressOf(func(s *address.Status) {
		ready(domain)(s)
		s.Until, s.Problem = clock.Add(20*day), "token_wrong"
	})
	d.see("20 January", "The server cannot renew it. Cloudflare does not know this token.")
	d.tap("Use another token")
	d.see("2 of 3")
}

// The panel lives, but the gate does not say how the address is.
func TestAddressUnseen(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	s.address.err = errors.New("no gate")
	d := s.home()
	d.see("It cannot read the safe address.")
	d.js(`location.hash = "server/address"`)
	d.see("cannot be read now")
	d.notSee("1 of 3")
}

// Each picture of the page of the address. TestSizes uses them too.
var addressScreens = []struct {
	name, see string
	status    func(s *address.Status)
	then      func(d *device)
}{
	{"address-name", "1 of 3", inNetwork, func(d *device) {
		d.fill("Name for this server", "nas")
		d.tap("Continue")
		d.see("Type a full name")
	}},
	{"address-token", "1 of 3", inNetwork, func(d *device) {
		d.fill("Name for this server", domain)
		d.tap("Continue")
		d.see("2 of 3")
	}},
	{"address-doing", "3 of 3", func(s *address.Status) { stopped("")(s); s.Step = "seen" }, nil},
	{"address-stopped", "3 of 3", func(s *address.Status) {
		stopped("name_taken")(s)
		s.Step, s.To = "name", "old-server.example.org"
		s.Revision = "confirmed"
		s.Conflicts = []string{"nas.example.net CNAME old-server.example.org", "home.nas.example.net A 203.0.113.17"}
	}, nil},
	{"address-limit", "3 of 3", func(s *address.Status) { stopped("limit")(s); s.Step, s.Next = "proof", clock.Add(day) }, nil},
	{"address-ready", "is ready", ready(domain), nil},
	{"address-hidden", "rebind", ready("hidden.example.net"), nil},
	{"address-long", "rebind", ready("the-server-in-the-house-of-the-family.a-very-long-name-for-a-domain.example.net"), nil},
	{"address-lost", "is off on the server", func(s *address.Status) { ready(domain)(s); s.Lost = "network" }, nil},
	{"address-stop", "Certificate", ready(domain), func(d *device) {
		d.tap("Stop using this address")
		d.see("opens only at its old address")
	}},
}

func TestAddressMissingCertificate(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	s.address.is(func(a *address.Status) { ready(domain)(a); a.Until = time.Time{}; a.Problem = "acme_down" })
	d := s.home()
	d.see("The safe address has no certificate")
	d.notSee(allGood)
	d.tap("Server")
	d.open("Safe address")
	d.see("Certificate unavailable")
	d.notSee("1970")
	d.notSee("Open the safe address")
}

func TestAddressHomeOnlyFallback(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	d := s.addressOf(func(a *address.Status) {
		ready("away.example.net")(a)
		a.Reach = "home"
		a.Private = false
		a.Network = ""
	})
	d.see("Open the home address")
	d.notSee("Turn on")
	if d.href("Open the home address") != strings.Replace(s.url, "localhost", "home.away.example.net", 1) {
		t.Error("no working link")
	}
}

func TestAddressCheckAfterNetworkChange(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	d := s.addressOf(ready(domain))
	d.see(domain + " is ready.")
	d.js(`const real=window.fetch; window.fetch=(url,...args)=>String(url).startsWith('https://') ? Promise.reject(Error('offline')) : real(url,...args);window.dispatchEvent(new Event('online'))`)
	d.see("DNS rebind protection")
}
