package screens

import (
	"context"
	"testing"
	"time"

	"github.com/chromedp/chromedp"
	"github.com/tarikbc/KnurlOS/internal/delivery"
)

// No network delivery or real browser permission in these tests. The TLS
// tests run the real sender against local receivers.
type channels struct {
	alerts delivery.Status
	signal delivery.SignalStatus
}

func (g *safeAddress) Alerts(context.Context) (delivery.Status, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	s := g.settings.alerts
	s.PublicKey = "AQID"
	s.Channels = append([]delivery.Channel{}, s.Channels...)
	return s, nil
}
func (g *safeAddress) AlertsEnabled(context.Context) (bool, error)    { return false, nil }
func (g *safeAddress) Deliver(context.Context, delivery.Change) error { return nil }
func (g *safeAddress) ChangeAlert(_ context.Context, op string, in delivery.Request) (delivery.Channel, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	c := delivery.Channel{ID: "test", Kind: "email", Destination: "a***@example.net", Receipt: delivery.Receipt{Accepted: clock, Attempt: clock}}
	if op == "subscribe" {
		c.Kind = "push"
		c.Destination = "example.net"
	}
	if op == "confirm" || op == "test" {
		if len(g.settings.alerts.Channels) == 0 {
			return c, delivery.ErrUnknown
		}
		c = g.settings.alerts.Channels[0]
		if op == "confirm" {
			now := time.Now()
			c.Confirmed = now
		}
	}
	g.settings.alerts.Channels = []delivery.Channel{c}
	if op == "remove" {
		g.settings.alerts.Channels = nil
	}
	return c, nil
}
func (g *safeAddress) SignalStatus(context.Context) (delivery.SignalStatus, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.settings.signal, nil
}
func (g *safeAddress) ChangeSignal(_ context.Context, in delivery.SignalRequest) (delivery.SignalStatus, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	s := delivery.SignalStatus{Enabled: in.Action != "stop"}
	if s.Enabled {
		s.Accepted = clock
		s.Attempt = clock
	}
	g.settings.signal = s
	return s, nil
}
func openAlerts(t *testing.T) *device {
	d := onPhone(phoneSite(t))
	d.tap("Server")
	d.see("Alerts")
	d.open("Alerts")
	d.see("This device", "Email", "Outside signal")
	return d
}
func TestEmailConsent(t *testing.T) {
	t.Parallel()
	d := openAlerts(t)
	d.open("Email")
	d.fill("Send alerts to", "alex@example.net")
	d.fill("Mail server", "smtp.example.net")
	d.fill("Account", "sender@example.net")
	d.fill("App password", "mail-test-only")
	d.fill("Password for the panel", "correct horse")
	d.tap("Send a test email")
	d.see("Check your inbox", "a***@example.net", "I received it")
	d.notSee("mail-test-only")
	d.notSee("Email alerts are on")
	d.tap("I received it")
	d.see("Email alerts are on")
	d.fill("Password for the panel", "correct horse")
	d.tap("Turn off email alerts")
	d.see("Outside signal")
	d.notSee("a***@example.net")
}
func TestSignalPrivacy(t *testing.T) {
	t.Parallel()
	d := openAlerts(t)
	d.open("Outside signal")
	d.see("Every minute", "After five minutes of silence")
	d.fill("Private check address", "https://example.net/test-only")
	d.fill("Password for the panel", "correct horse")
	d.tap("Send a test signal")
	d.see("Test signal accepted", "Last answer")
	d.notSee("test-only")
	d.tap("Stop the signal")
	d.see("Stop the signal?")
	d.fill("Password for the panel", "correct horse")
	d.tap("Stop sending")
	d.see("The signal is off")
}
func TestAlertConsent(t *testing.T) {
	t.Parallel()
	d := openAlerts(t)
	d.js(`window.asked=0;Object.defineProperty(Notification,'requestPermission',{value:async()=>{window.asked++;return 'denied'}})`)
	d.open("This device")
	d.see("Get an alert here?")
	if ask[int](d, "window.asked") != 0 {
		t.Fatal("prompted before consent")
	}
	d.tap("Not now")
	d.open("This device")
	d.fill("Password for the panel", "correct horse")
	d.tap("Allow alerts on this device")
	d.see("This device blocks alerts", "Set up email instead")
	if ask[int](d, "window.asked") != 1 {
		t.Fatal("permission")
	}
}
func TestPushConfirmation(t *testing.T) {
	t.Parallel()
	d := openAlerts(t)
	d.js(`Object.defineProperty(Notification,'requestPermission',{value:async()=> 'granted'})
 Object.defineProperty(ServiceWorkerRegistration.prototype,'pushManager',{get(){return {getSubscription:async()=>null,subscribe:async()=>({toJSON:()=>({endpoint:'https://example.net/push',keys:{auth:'test',p256dh:'test'}})})}}});void 0`)
	d.open("This device")
	d.fill("Password for the panel", "correct horse")
	d.tap("Allow alerts on this device")
	d.see("Did the alert arrive?", "I received it")
	d.notSee("Alerts are on")
	d.tap("I received it")
	d.see("Alerts are on", "Turn off alerts here")
}

func alertView(t *testing.T, which string) *device {
	d := openAlerts(t)
	switch which {
	case "allow", "blocked", "accepted", "enabled":
		d.open("This device")
		d.see("Get an alert here?")
		if which == "allow" {
			return d
		}
		d.js(`Object.defineProperty(Notification,'requestPermission',{value:async()=> '` + map[bool]string{true: "denied", false: "granted"}[which == "blocked"] + `'})
  Object.defineProperty(ServiceWorkerRegistration.prototype,'pushManager',{get(){return {getSubscription:async()=>null,subscribe:async()=>({toJSON:()=>({endpoint:'https://example.net/push',keys:{auth:'test',p256dh:'test'}})})}}});void 0`)
		d.fill("Password for the panel", "correct horse")
		d.tap("Allow alerts on this device")
		if which == "blocked" {
			d.see("This device blocks alerts")
			return d
		}
		d.see("Did the alert arrive?")
		if which == "enabled" {
			d.tap("I received it")
			d.see("Alerts are on")
		}
	case "email", "inbox", "confirmed":
		d.open("Email")
		d.see("Send alerts to")
		if which == "email" {
			return d
		}
		d.fill("Send alerts to", "alex@example.net")
		d.fill("Mail server", "smtp.example.net")
		d.fill("Account", "sender@example.net")
		d.fill("App password", "synthetic")
		d.fill("Password for the panel", "correct horse")
		d.tap("Send a test email")
		d.see("Check your inbox")
		if which == "confirmed" {
			d.tap("I received it")
			d.see("Email alerts are on")
		}
	case "signal", "sent", "stop", "off":
		d.open("Outside signal")
		d.see("After five minutes of silence")
		if which == "signal" {
			return d
		}
		d.fill("Private check address", "https://example.net/test")
		d.fill("Password for the panel", "correct horse")
		d.tap("Send a test signal")
		d.see("Test signal accepted")
		if which == "sent" {
			return d
		}
		d.tap("Stop the signal")
		d.see("Stop the signal?")
		if which == "off" {
			d.fill("Password for the panel", "correct horse")
			d.tap("Stop sending")
			d.see("The signal is off")
		}
	}
	return d
}

// Exercise the production worker handler with a local notification sink.
// Reload clears its in-memory state, but must not let an older push win.
func TestPushOrderAcrossRestart(t *testing.T) {
	t.Parallel()
	d := newSite(t).device(still)
	for i := 0; i < 2; i++ {
		if i == 1 {
			d.do(chromedp.Reload())
		}
		d.see("Setup code")
		d.js(`(async()=>{
   window.received=[]
   window.registration={showNotification:async title=>{received.push(title)}}
   await import('/worker.js')
   window.sendNotice=async(at,title)=>{
    const e=new Event('push')
    e.data={json:()=>({id:'incident',title,body:'test',path:'/#home',at})}
    let promise
    e.waitUntil=p=>{promise=p}
    window.dispatchEvent(e)
    await promise
   }
  })()`)
		if i == 0 {
			d.js("sendNotice(200,'resolved')")
			d.wait("resolution missing", "received.join()=='resolved'")
			continue
		}
		d.js("sendNotice(100,'old')")
		if ask[int](d, "received.length") != 0 {
			t.Fatal("late warning replaced recovery")
		}
		d.js("sendNotice(300,'new')")
		d.wait("new incident missing", "received.join()=='new'")
	}
}
