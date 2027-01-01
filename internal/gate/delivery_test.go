package gate

import (
	"bufio"
	"bytes"
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/tarikbc/KnurlOS/internal/delivery"
)

const endpoint = "https://example.com/sensitive-path"
const testIncident = "deadbeefdeadbeefdeadbeefdeadbeef"

func subscription(t *testing.T) delivery.Request {
	var sub delivery.Subscription
	sub.Endpoint = endpoint
	key, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	sub.Keys.P256dh = base64.RawURLEncoding.EncodeToString(key.PublicKey().Bytes())
	sub.Keys.Auth = base64.RawURLEncoding.EncodeToString([]byte("0123456789abcdef"))
	return delivery.Request{Subscription: sub}
}

func localReceiver(t *testing.T, h http.HandlerFunc) (*Delivery, *httptest.Server) {
	t.Helper()
	server := httptest.NewTLSServer(h)
	t.Cleanup(server.Close)
	d, err := newDelivery(t.TempDir(), func() string { return "nas.example.net" })
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(d.close)
	stubNetwork(t, d, server.Certificate(), server.Listener.Addr().String())
	return d, server
}

// A verified certificate and a real TLS connection. Only the test dialer
// routes the otherwise eligible public name to this disposable receiver.
func stubNetwork(t *testing.T, d *Delivery, cert *x509.Certificate, local string) {
	d.net.roots = x509.NewCertPool()
	d.net.roots.AddCert(cert)
	d.net.lookup = func(_ context.Context, name string) ([]netip.Addr, error) {
		if name != "example.com" {
			return nil, errors.New("unexpected host")
		}
		return []netip.Addr{netip.MustParseAddr("93.184.216.34")}, nil
	}
	d.net.dial = func(ctx context.Context, network, addr string) (net.Conn, error) {
		host, port, _ := net.SplitHostPort(addr)
		if host != "93.184.216.34" || port != "443" && port != "465" {
			return nil, errors.New("destination changed")
		}
		return (&net.Dialer{}).DialContext(ctx, network, local)
	}
}

func TestPushLifecycle(t *testing.T) {
	ctx := t.Context()
	topics := make(chan string, 4)
	d, _ := localReceiver(t, func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if r.Method != "POST" || r.Header.Get("Content-Encoding") != "aes128gcm" || len(body) < 128 || bytes.Contains(body, []byte("KnurlOS")) || r.Header.Get("Authorization") == "" {
			t.Error("unencrypted or unsigned push")
		}
		topics <- r.Header.Get("Topic")
		w.WriteHeader(201)
	})
	keys, err := d.Alerts(ctx)
	if err != nil || len(keys.PublicKey) < 60 {
		t.Fatal(keys, err)
	}
	in := subscription(t)
	ch, err := d.ChangeAlert(ctx, "subscribe", in)
	if err != nil || ch.Accepted.IsZero() || !ch.Confirmed.IsZero() {
		t.Fatal(ch, err)
	}
	<-topics
	if active, _ := d.AlertsEnabled(ctx); active {
		t.Fatal("receiver did not confirm")
	}
	ref := delivery.Request{ID: ch.ID}
	ch, err = d.ChangeAlert(ctx, "confirm", ref)
	if err != nil || ch.Confirmed.IsZero() {
		t.Fatal(ch, err)
	}
	if active, _ := d.AlertsEnabled(ctx); !active {
		t.Fatal("missing consent")
	}
	for _, transition := range []string{"open", "resolved"} {
		if err := d.Deliver(ctx, delivery.Change{ID: testIncident, Destination: "/#server/disks", Transition: transition, At: time.Now()}); err != nil {
			t.Fatal(err)
		}
		select {
		case got := <-topics:
			if got != testIncident {
				t.Fatal("unrelated push topic", got)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("no delivery")
		}
	}
	st, err := os.Stat(filepath.Join(d.dir, "delivery.json"))
	if err != nil || st.Mode().Perm() != 0600 {
		t.Fatal(st, err)
	}
	fresh, err := newDelivery(d.dir, func() string { return "nas.example.net" })
	if err != nil {
		t.Fatal(err)
	}
	defer fresh.close()
	status, err := fresh.Alerts(ctx)
	if err != nil || status.PublicKey != keys.PublicKey || len(status.Channels) != 1 || status.Channels[0].Confirmed.IsZero() {
		t.Fatal(status, err)
	}
	wire, _ := json.Marshal(status)
	for _, value := range []string{"sensitive-path", in.Subscription.Keys.Auth, in.Subscription.Keys.P256dh} {
		if bytes.Contains(wire, []byte(value)) {
			t.Fatal("credential in response")
		}
	}
	if _, err = d.ChangeAlert(ctx, "remove", ref); err != nil {
		t.Fatal(err)
	}
	if active, _ := d.AlertsEnabled(ctx); active {
		t.Fatal("not removed")
	}
}
func TestExpiredEndpoint(t *testing.T) {
	for _, code := range []int{404, 410} {
		t.Run(fmt.Sprint(code), func(t *testing.T) {
			var calls atomic.Int32
			d, _ := localReceiver(t, func(w http.ResponseWriter, r *http.Request) { calls.Add(1); w.WriteHeader(code) })
			ch, err := d.ChangeAlert(t.Context(), "subscribe", subscription(t))
			if err != nil || ch.Problem != "expired" || !ch.Accepted.IsZero() {
				t.Fatal(ch, err)
			}
			if _, e := d.ChangeAlert(t.Context(), "test", delivery.Request{ID: ch.ID}); !errors.Is(e, delivery.ErrUnknown) {
				t.Fatal("an expired endpoint is still in use", e)
			}
			b, err := os.ReadFile(filepath.Join(d.dir, "delivery.json"))
			if err != nil || bytes.Contains(b, []byte("sensitive-path")) || calls.Load() != 1 {
				t.Fatal("expired subscription retained", err)
			}
		})
	}
}

func TestDestinationChecks(t *testing.T) {
	for _, bad := range []string{"http://example.com/check", "https://user:pass@example.com/check", "https://127.0.0.1/check", "https://[::1]/check", "https://localhost/check", "https://example.com/check#private", "https://sub.local/check", "https://example.com:25/check"} {
		if validURL(bad) {
			t.Error("accepted", bad)
		}
	}
	for _, bad := range []string{"127.0.0.1", "100.64.0.1", "10.1.0.4", "172.16.1.4", "192.168.1.1", "169.254.169.254", "255.255.255.255", "::1", "::ffff:192.168.0.1", "fe80::1", "fd12::1", "64:ff9b::a00:1", "2002:7f00:1::1", "224.0.0.1"} {
		if publicIP(netip.MustParseAddr(bad)) {
			t.Error("accepted", bad)
		}
	}
	var calls atomic.Int32
	d, _ := localReceiver(t, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		http.Redirect(w, r, endpoint+"/another", 307)
	})
	ch, err := d.ChangeAlert(t.Context(), "subscribe", subscription(t))
	if err != nil || ch.Problem != "rejected" || calls.Load() != 1 {
		t.Fatal("followed redirect", ch, err, calls.Load())
	}
	d.net.lookup = func(context.Context, string) ([]netip.Addr, error) {
		return []netip.Addr{netip.MustParseAddr("93.184.216.34"), netip.MustParseAddr("127.0.0.1")}, nil
	}
	_, _ = d.ChangeAlert(t.Context(), "test", delivery.Request{ID: ch.ID})
	if calls.Load() != 1 {
		t.Fatal("mixed public and private answers were dialed")
	}
}
func TestAlertRetryAndOptOut(t *testing.T) {
	var calls atomic.Int32
	d, _ := localReceiver(t, func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) > 1 {
			w.WriteHeader(429)
		}
	})
	d.retry = time.Millisecond * 25
	ch, err := d.ChangeAlert(t.Context(), "subscribe", subscription(t))
	if err != nil {
		t.Fatal(err)
	}
	ref := delivery.Request{ID: ch.ID}
	if _, err = d.ChangeAlert(t.Context(), "confirm", ref); err != nil {
		t.Fatal(err)
	}
	if err = d.Deliver(t.Context(), delivery.Change{ID: testIncident, Transition: "open", Destination: "/#home", At: time.Now()}); err != nil {
		t.Fatal(err)
	}
	for end := time.Now().Add(time.Second); time.Now().Before(end) && calls.Load() < 4; {
		time.Sleep(time.Millisecond * 5)
	}
	time.Sleep(time.Millisecond * 150)
	if calls.Load() != 4 {
		t.Fatal("unexpected retry count", calls.Load())
	}
	status, _ := d.Alerts(t.Context())
	if status.Channels[0].Problem != "limited" {
		t.Fatal("429 was hidden")
	}
	d.retry = 200 * time.Millisecond
	if err = d.Deliver(t.Context(), delivery.Change{ID: testIncident, Transition: "resolved", Destination: "/#home", At: time.Now()}); err != nil {
		t.Fatal(err)
	}
	for end := time.Now().Add(time.Second); time.Now().Before(end) && calls.Load() < 5; {
		time.Sleep(time.Millisecond * 5)
	}
	if _, err = d.ChangeAlert(t.Context(), "remove", ref); err != nil {
		t.Fatal(err)
	}
	time.Sleep(270 * time.Millisecond)
	if calls.Load() != 5 {
		t.Fatal("pending retry continued after removal", calls.Load())
	}
}

func TestMailTLS(t *testing.T) {
	// Reuse a locally generated test certificate trusted only by the test.
	d, s := localReceiver(t, func(w http.ResponseWriter, r *http.Request) { t.Error("HTTP instead of SMTP") })
	l, err := tls.Listen("tcp", "127.0.0.1:0", s.TLS.Clone())
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	stubNetwork(t, d, s.Certificate(), l.Addr().String())
	mail := delivery.Request{To: "alex@example.net", Host: "example.com", Username: "sender@example.net", AppPassword: "mail-secret"}
	messages := make(chan string, 3)
	go func() {
		for {
			conn, err := l.Accept()
			if err != nil {
				return
			}
			serveMail(conn, messages)
		}
	}()
	ch, err := d.ChangeAlert(t.Context(), "email", mail)
	if err != nil || ch.Accepted.IsZero() {
		t.Fatal(ch, err)
	}
	select {
	case msg := <-messages:
		if strings.Contains(msg, mail.AppPassword) || !strings.Contains(msg, "Subject:") {
			t.Error("bad test message")
		}
	case <-time.After(time.Second):
		t.Fatal("no test email")
	}
	if _, err := d.ChangeAlert(t.Context(), "confirm", delivery.Request{ID: ch.ID}); err != nil {
		t.Fatal(err)
	}
	for _, transition := range []string{"open", "resolved"} {
		if err := d.Deliver(t.Context(), delivery.Change{ID: testIncident, Transition: transition, Destination: "/#home", At: time.Now()}); err != nil {
			t.Fatal(err)
		}
		select {
		case msg := <-messages:
			if strings.Contains(msg, mail.AppPassword) || strings.Contains(msg, "/#") || strings.Contains(msg, testIncident) {
				t.Error("personal detail in mail")
			}
			if transition == "open" {
				mail.ID = msg
			} else if msg == mail.ID {
				t.Error("resolution is indistinguishable")
			}
		case <-time.After(2 * time.Second):
			t.Fatal("no email")
		}
	}
	// A new gate does not trust this private test issuer.
	other, err := newDelivery(t.TempDir(), func() string { return "nas.example.net" })
	if err != nil {
		t.Fatal(err)
	}
	defer other.close()
	stubNetwork(t, other, s.Certificate(), l.Addr().String())
	other.net.roots = x509.NewCertPool()
	ch, err = other.ChangeAlert(t.Context(), "email", mail)
	if err != nil || ch.Problem != "unreachable" || !ch.Accepted.IsZero() {
		t.Fatal("an untrusted mail server received credentials", ch, err)
	}
}

func serveMail(conn net.Conn, messages chan string) {
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(2 * time.Second))
	rd := bufio.NewReader(conn)
	io.WriteString(conn, "220 sample ESMTP\r\n")
	for {
		line, err := rd.ReadString('\n')
		if err != nil {
			return
		}
		reply := "250 OK"
		switch {
		case strings.HasPrefix(line, "EHLO"):
			reply = "250-sample\r\n250 AUTH PLAIN"
		case strings.HasPrefix(line, "AUTH PLAIN "):
			reply = "235 OK"
		case strings.HasPrefix(line, "DATA"):
			io.WriteString(conn, "354 send\r\n")
			var message strings.Builder
			for {
				part, err := rd.ReadString('\n')
				if err != nil {
					return
				}
				if part == ".\r\n" {
					break
				}
				message.WriteString(part)
			}
			messages <- message.String()
		case strings.HasPrefix(line, "QUIT"):
			io.WriteString(conn, "221 goodbye\r\n")
			return
		}
		io.WriteString(conn, reply+"\r\n")
	}
}

func TestPendingEnrollmentCannotReceiveIncidents(t *testing.T) {
	var sent atomic.Int32
	d, _ := localReceiver(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Topic") != "test" {
			sent.Add(1)
		}
		w.WriteHeader(201)
	})
	ctx := t.Context()
	first, err := d.ChangeAlert(ctx, "subscribe", subscription(t))
	if err != nil {
		t.Fatal(err)
	}
	change := delivery.Change{ID: testIncident, At: time.Now(), Destination: "/#home", Transition: "open"}
	if err := d.Deliver(ctx, change); err != nil {
		t.Fatal(err)
	}
	d.mu.Lock()
	jobs := len(d.jobs)
	d.mu.Unlock()
	if sent.Load() != 0 || jobs != 0 {
		t.Fatal("unconfirmed subscription received an alert")
	}
	// A page left open with an earlier confirmation must not approve other keys.
	newer, err := d.ChangeAlert(ctx, "subscribe", subscription(t))
	if err != nil {
		t.Fatal(err)
	}
	if first.ID == newer.ID {
		t.Fatal("a new enrollment reused the previous confirmation ID")
	}
	if _, err := d.ChangeAlert(ctx, "confirm", delivery.Request{ID: first.ID}); !errors.Is(err, delivery.ErrUnknown) {
		t.Fatal(err)
	}
	if on, _ := d.AlertsEnabled(ctx); on {
		t.Fatal("confirmation applied to a different subscription")
	}
}

func TestStableVAPIDKeyBeforeEnrollment(t *testing.T) {
	d, _ := localReceiver(t, func(w http.ResponseWriter, r *http.Request) { t.Error("enrollment made a network request") })
	first, err := d.Alerts(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	restart, err := newDelivery(d.dir, d.name)
	if err != nil {
		t.Fatal(err)
	}
	defer restart.close()
	second, err := restart.Alerts(t.Context())
	if err != nil || first.PublicKey != second.PublicKey {
		t.Fatal("restart invalidated an outstanding subscription")
	}
}

func TestCancelledAlertTest(t *testing.T) {
	waiting := make(chan struct{})
	d, _ := localReceiver(t, func(w http.ResponseWriter, r *http.Request) {
		io.Copy(io.Discard, r.Body)
		close(waiting)
		select {
		case <-r.Context().Done():
		case <-time.After(2 * time.Second):
			t.Error("upstream request survived opt-out")
		}
	})
	in := subscription(t)
	done := make(chan error, 1)
	go func() { _, err := d.ChangeAlert(t.Context(), "subscribe", in); done <- err }()
	select {
	case <-waiting:
	case <-time.After(2 * time.Second):
		t.Fatal("no test")
	}
	status, err := d.Alerts(t.Context())
	if err != nil || len(status.Channels) != 1 {
		t.Fatal(err)
	}
	id := status.Channels[0].ID
	if _, err := d.ChangeAlert(t.Context(), "remove", delivery.Request{ID: id}); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if !errors.Is(err, delivery.ErrUnknown) {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("send did not stop")
	}
	if s, _ := d.Alerts(t.Context()); len(s.Channels) != 0 {
		t.Fatal("test revived a deleted channel")
	}
}

func TestResolutionRetiresAnOldAlert(t *testing.T) {
	var sent atomic.Int32
	d, _ := localReceiver(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Topic") == testIncident {
			sent.Add(1)
		}
		w.WriteHeader(http.StatusCreated)
	})
	ctx := t.Context()
	ch, err := d.ChangeAlert(ctx, "subscribe", subscription(t))
	if err != nil {
		t.Fatal(err)
	}
	if _, err = d.ChangeAlert(ctx, "confirm", delivery.Request{ID: ch.ID}); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	send := func(transition string, at time.Time) {
		t.Helper()
		if err := d.Deliver(ctx, delivery.Change{ID: testIncident, At: at, Transition: transition, Destination: "/#home"}); err != nil {
			t.Fatal(err)
		}
		for deadline := time.Now().Add(time.Second); time.Now().Before(deadline); {
			d.mu.Lock()
			busy := len(d.jobs) > 0
			d.mu.Unlock()
			if !busy {
				return
			}
			time.Sleep(time.Millisecond)
		}
		t.Fatal("delivery did not end")
	}
	send("open", now)
	send("resolved", now.Add(time.Second))
	send("open", now)
	if n := sent.Load(); n != 2 {
		t.Fatalf("a late duplicate replaced the resolution (%d sends)", n)
	}
}

func TestMaskedDestinationsRemainDistinct(t *testing.T) {
	d, _ := localReceiver(t, func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusCreated) })
	labels := map[string]bool{}
	for _, part := range []string{"private-phone", "private-desktop"} {
		in := subscription(t)
		in.Subscription.Endpoint += "/" + part
		ch, err := d.ChangeAlert(t.Context(), "subscribe", in)
		if err != nil || strings.Contains(ch.Destination, part) || strings.Contains(ch.Destination, "example.com") {
			t.Fatal("exposed the push endpoint", err)
		}
		if labels[ch.Destination] {
			t.Fatal("device descriptions are identical")
		}
		labels[ch.Destination] = true
	}
}
