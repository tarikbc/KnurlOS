package screens

import (
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/chromedp/cdproto/webauthn"
	"github.com/chromedp/chromedp"

	"github.com/tarikbc/KnurlOS/internal/look"
)

func phoneSite(t *testing.T) *site {
	s := newSite(t).withOwner("Alex")
	s.address.is(ready(domain))
	s.url = strings.Replace(s.url, "localhost", domain, 1)
	return s
}

func onPhone(s *site) *device {
	d := s.device(still, command(webauthn.Enable, webauthn.EnableParams{}), command(webauthn.AddVirtualAuthenticator, webauthn.AddVirtualAuthenticatorParams{Options: &webauthn.VirtualAuthenticatorOptions{
		Protocol: webauthn.AuthenticatorProtocolCtap2, Transport: webauthn.AuthenticatorTransportInternal, HasResidentKey: true, HasUserVerification: true, IsUserVerified: true, AutomaticPresenceSimulation: true,
	}}))
	d.signIn("Alex", "correct horse")
	d.see(allGood)
	return d
}

// The account row and the tray share the title "Add this device".
// Wait for the tray itself and its movement before clicking the field.
func (d *device) openPasskeyForm() {
	d.t.Helper()
	d.tap("Turn it on")
	d.see("Type your password one time")
	d.rests()
}

func TestPasskeyDevice(t *testing.T) {
	t.Parallel()
	s := phoneSite(t)
	d := onPhone(s)
	d.see("Turn it on")
	d.openPasskeyForm()
	d.fill("Password", "wrong")
	d.tap("Add this device")
	d.see("This password is not correct")
	d.fill("Password", "correct horse")
	d.tap("Add this device")
	d.wait("the passkey was not added", "!document.querySelector('dialog')")
	d.signOut()
	d.see("Sign in with this device")
	d.tap("Sign in with this device")
	d.see(allGood)
	d.notSee("Turn it on")
	d.tap("Server")
	d.open("You")
	d.see("This device")
	d.click(`//button[contains(@class,'row') and contains(.,'This device')]`)
	d.see("Remove this device")
	d.tap("Remove this device")
	d.see("Add this device")
	d.tap("Sign out")
	d.see("Sign in with this device")
	d.tap("Sign in with this device")
	d.see("That did not work")
	d.notSee(allGood)
	d.tap("Use the password")
	d.signIn("Alex", "correct horse")
	d.see(allGood)
}

func TestPhoneNeedsName(t *testing.T) {
	t.Parallel()
	s := newSite(t).withOwner("Alex")
	s.url = strings.Replace(s.url, "localhost", "127.0.0.1", 1)
	d := s.device()
	d.see("I forgot the password")
	d.notSee("Sign in with this device")
	d.signIn("Alex", "correct horse")
	d.see(allGood)
	d.tap("Server")
	d.open("You")
	d.see("Put the panel on your phone")
	d.notSee("Add this device")
	d.open("Put the panel on your phone")
	d.see("Make a safe address")
	d.tap("Make a safe address")
	d.see("Choose with care")
}

func TestPhoneOffline(t *testing.T) {
	t.Parallel()
	s := phoneSite(t)
	d := onPhone(s)
	d.wait("worker did not take control", "!!navigator.serviceWorker.controller")
	s.stopGate()
	d.do(chromedp.Reload())
	d.see("Cannot reach the server", "The last answer came", "Before that")
	d.notSee(allGood)
	d.wait("no grey disk plate", "!!document.querySelector('.stale .slot')")
}

func TestPhoneUpdate(t *testing.T) {
	t.Parallel()
	s := phoneSite(t)
	d := onPhone(s)
	d.wait("worker did not take control", "!!navigator.serviceWorker.controller")
	d.signOut()
	d.see("I forgot the password")
	s.updated.Store(true)
	d.do(chromedp.Reload())
	d.see("New version")
	s.stopGate()
	d.do(chromedp.Reload())
	d.notSee("Before that")
	d.notSee(allGood)
}

func phoneView(t *testing.T, place string) *device {
	d := onPhone(phoneSite(t))
	d.see("Turn it on")
	switch place {
	case "add":
		d.openPasskeyForm()
	case "qr":
		d.tap("Server")
		d.open("You")
		d.open("Put the panel on your phone")
		d.see(domain, "On an iPhone", "On an Android phone")
		d.wait("missing QR code", "document.querySelector('img.qr')?.naturalWidth > 0")
	case "face", "remove":
		d.openPasskeyForm()
		d.fill("Password", "correct horse")
		d.tap("Add this device")
		d.wait("device was not added", "!!localStorage.device && !document.querySelector('dialog')")
		if place == "face" {
			d.signOut()
			d.see("Use the password")
		} else {
			d.tap("Server")
			d.open("You")
			d.click(`//button[contains(@class,'row') and contains(.,'This device')]`)
			d.see("Remove this device")
		}
	case "account":
		d.tap("Server")
		d.open("You")
		d.see("Add this device")
	}
	return d
}

func TestPhoneOfflinePrivacy(t *testing.T) {
	t.Parallel()
	s := phoneSite(t)
	d := onPhone(s)
	d.wait("worker did not take control", "!!navigator.serviceWorker.controller")
	if ask[bool](d, `localStorage.last.includes("Jellyfin") || localStorage.last.includes("serial") || localStorage.last.includes("path")`) {
		t.Fatal("saved more than the disk plate")
	}
	if ask[bool](d, `(async () => {
  for (const key of await caches.keys()) {
   const cache = await caches.open(key)
   for (const request of await cache.keys()) if (new URL(request.url).pathname.startsWith('/api/')) return true
  }
  return false
 })()`) {
		t.Fatal("API in the cache")
	}
	d.signOut()
	d.see("I forgot the password")
	d.wait("the old values survived sign out", "!localStorage.last")
	s.stopGate()
	d.do(chromedp.Reload())
	d.see("Cannot reach the server")
	d.notSee("Before that")
}

func TestPhoneOfferOnce(t *testing.T) {
	t.Parallel()
	s := phoneSite(t)
	d := onPhone(s)
	d.see("Turn it on")
	d.do(chromedp.Reload())
	d.see(allGood)
	d.notSee("Turn it on")
	d.tap("Server")
	d.open("You")
	d.see("Add this device")
}

func TestPhoneHomeName(t *testing.T) {
	t.Parallel()
	s := phoneSite(t)
	d := onPhone(s)
	d.see("Turn it on")
	d.openPasskeyForm()
	d.fill("Password", "correct horse")
	d.tap("Add this device")
	d.wait("passkey not added", "!document.querySelector('dialog') && !!localStorage.device")
	d.signOut()
	d.see("Sign in with this device")
	d.do(chromedp.Navigate(strings.Replace(s.url, domain, "home."+domain, 1)))
	d.see("Sign in with this device")
	d.tap("Sign in with this device")
	d.see(allGood)
}

func TestPhoneAddressWarning(t *testing.T) {
	t.Parallel()
	d := newSite(t).addressOf(inNetwork)
	d.see("1 of 3", "passkeys")
}

func TestPhoneOfflineFaults(t *testing.T) {
	t.Parallel()
	s := phoneSite(t)
	d := onPhone(s)
	d.wait("no worker", "!!navigator.serviceWorker.controller")
	s.with(aServer(without(2), func(f *look.Facts) { f.Health.Values[hdd(1).ID] = look.Health{Failing: true} }))
	d.do(chromedp.Reload())
	d.see("Disk 2 is not here")
	s.stopGate()
	d.do(chromedp.Reload())
	d.see("Before that", "Disk 2", "Not here", "It will fail")
	d.notSee("Healthy")
	if ask[bool](d, `localStorage.last.includes("9PX4") || localStorage.last.includes("7KD2")`) {
		t.Error("saved a serial number")
	}
}

func TestPhoneOfflineRecovery(t *testing.T) {
	t.Parallel()
	s := phoneSite(t)
	d := onPhone(s)
	d.wait("no worker", "!!navigator.serviceWorker.controller")
	s.hang.Store(true)
	d.do(chromedp.Reload())
	d.see("Cannot reach the server", "Before that")
	first := d.text()
	d.wait("the last answer never gets older", "document.body.innerText.replace(/\\s+/g,' ').trim()!="+strconv.Quote(first))
	s.hang.Store(false)
	d.seeWithin(14*time.Second, allGood)
}

func TestDeviceRemovalExplainsSession(t *testing.T) {
	t.Parallel()
	d := phoneView(t, "remove")
	d.see("Existing sessions stay open")
}

// Removing a passkey from a second device rejects the next sign-in.
// A password reset with the server code is what ends existing sessions.
func TestRemoveFromAnotherDevice(t *testing.T) {
	t.Parallel()
	s := phoneSite(t)
	phone := onPhone(s)
	phone.see("Turn it on")
	phone.openPasskeyForm()
	phone.fill("Password", "correct horse")
	phone.tap("Add this device")
	phone.wait("passkey missing", "!!localStorage.device && !document.querySelector('dialog')")
	phone.signOut()
	phone.see("Sign in with this device")
	phone.tap("Sign in with this device")
	phone.see(allGood)

	other := s.device(still)
	other.signIn("Alex", "correct horse")
	other.see(allGood)
	other.tap("Server")
	other.open("You")
	other.open("Computer")
	other.see("Existing sessions stay open")
	other.tap("Remove this device")
	other.wait("removal failed", "!document.querySelector('dialog') && !document.body.innerText.includes('Computer')")
	phone.do(chromedp.Reload())
	phone.see(allGood)
	phone.signOut()
	phone.see("Sign in with this device")
	phone.tap("Sign in with this device")
	phone.see("That did not work")
	phone.notSee(allGood)
}
