package gate

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/tarikbc/KnurlOS/internal/delivery"
)

// A manual clock drives the same one-shot timers as the real gate.
type manualClock struct {
	mu     sync.Mutex
	t      time.Time
	alarms chan alarm
}
type alarm struct {
	in time.Duration
	at chan time.Time
}

func (c *manualClock) now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *manualClock) after(d time.Duration) <-chan time.Time {
	a := alarm{d, make(chan time.Time, 1)}
	c.alarms <- a
	return a.at
}
func (c *manualClock) tick(t *testing.T) {
	t.Helper()
	select {
	case a := <-c.alarms:
		if a.in != time.Minute {
			t.Errorf("unexpected interval %s", a.in)
		}
		c.mu.Lock()
		c.t = c.t.Add(a.in)
		a.at <- c.t
		c.mu.Unlock()
	case <-time.After(time.Second):
		t.Fatal("no timer")
	}
}
func TestSignalTiming(t *testing.T) {
	var calls atomic.Int32
	d, _ := localReceiver(t, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		body, _ := io.ReadAll(r.Body)
		if len(body) > 0 || r.Header.Get("Authorization") != "" || r.Header.Get("User-Agent") != "" || r.Header.Get("Referer") != "" || r.Header.Get("Cookie") != "" {
			t.Error("identifiers on signal")
		}
		w.WriteHeader(204)
	})
	clock := &manualClock{t: time.Now(), alarms: make(chan alarm, 4)}
	d.now = clock.now
	d.signal.after = clock.after
	c, err := d.ChangeSignal(t.Context(), delivery.SignalRequest{Action: "set", URL: endpoint})
	if err != nil || !c.Enabled || c.Accepted.IsZero() {
		t.Fatal(c, err)
	}
	go d.signal.Run(t.Context())
	for i := 2; i <= 4; i++ {
		clock.tick(t)
		for until := time.Now().Add(time.Second); time.Now().Before(until) && int(calls.Load()) != i; {
			time.Sleep(time.Millisecond)
		}
		if int(calls.Load()) != i {
			t.Fatal(calls.Load(), i)
		}
	}
	out, err := d.ChangeSignal(t.Context(), delivery.SignalRequest{Action: "stop"})
	if err != nil || out.Enabled || !out.Accepted.IsZero() {
		t.Fatal(out, err)
	}
	time.Sleep(15 * time.Millisecond)
	if calls.Load() != 4 {
		t.Fatal("calls after stop", calls.Load())
	}
}

func TestSilentServer(t *testing.T) {
	// A separate receiver observes a network cut. The gate stays running
	// but cannot claim that the receiver accepted a failed signal.
	clock := &manualClock{t: time.Now(), alarms: make(chan alarm, 4)}
	receipts := make(chan time.Time, 10)
	d, _ := localReceiver(t, func(w http.ResponseWriter, r *http.Request) {
		receipts <- clock.now()
		w.WriteHeader(http.StatusNoContent)
	})
	d.now = clock.now
	d.signal.after = clock.after
	connect := d.net.dial
	var disconnected atomic.Bool
	d.net.dial = func(ctx context.Context, network, addr string) (net.Conn, error) {
		if disconnected.Load() {
			return nil, errors.New("no network")
		}
		return connect(ctx, network, addr)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	go d.signal.Run(ctx)
	select {
	case <-receipts:
		t.Fatal("signal without consent")
	case <-time.After(10 * time.Millisecond):
	}
	good, err := d.ChangeSignal(ctx, delivery.SignalRequest{Action: "set", URL: endpoint})
	if err != nil || good.Accepted.IsZero() {
		t.Fatal(good, err)
	}
	last := <-receipts
	disconnected.Store(true)
	warning := false
	warnings, recovered := 0, 0
	for minute := 1; minute <= 9; minute++ {
		if minute == 8 {
			disconnected.Store(false)
		}
		clock.tick(t)
		// An alarm for the next minute proves that the current attempt ended.
		select {
		case a := <-clock.alarms:
			clock.alarms <- a
		case <-time.After(time.Second):
			t.Fatal("no further signal scheduled")
		}
		select {
		case last = <-receipts:
			if warning {
				recovered++
			}
			warning = false
		default:
			if !warning && clock.now().Sub(last) >= 5*time.Minute {
				warnings++
				warning = true
				if minute != 5 {
					t.Errorf("warning after %d minutes", minute)
				}
			}
		}
		status, _ := d.SignalStatus(ctx)
		if !last.Equal(status.Accepted) || disconnected.Load() != (status.Problem == "unreachable") {
			t.Fatalf("minute %d, %+v, receiver last %s", minute, status, last)
		}
	}
	if warnings != 1 || recovered != 1 {
		t.Fatalf("%d warnings, %d recoveries", warnings, recovered)
	}
}

func TestSignalPrivacy(t *testing.T) {
	d, _ := localReceiver(t, func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(503); io.WriteString(w, endpoint) })
	status, err := d.ChangeSignal(t.Context(), delivery.SignalRequest{Action: "set", URL: endpoint})
	if err != nil || status.Problem == "" || !status.Accepted.IsZero() {
		t.Fatal(status, err)
	}
	b, _ := json.Marshal(status)
	if strings.Contains(string(b), "sensitive-path") {
		t.Fatal("URL in status")
	}
	for _, bad := range []string{"http://example.com/check", "https://localhost/secret", "https://user@example.com/secret"} {
		if _, err = d.ChangeSignal(t.Context(), delivery.SignalRequest{Action: "set", URL: bad}); err != delivery.ErrInvalid {
			t.Error("invalid destination", err)
		}
	}
}

func TestSignalStopCancelsAttempt(t *testing.T) {
	waiting := make(chan struct{})
	d, _ := localReceiver(t, func(w http.ResponseWriter, r *http.Request) {
		close(waiting)
		select {
		case <-r.Context().Done():
		case <-time.After(2 * time.Second):
			t.Error("late heartbeat")
		}
	})
	done := make(chan delivery.SignalStatus, 1)
	go func() {
		s, _ := d.ChangeSignal(t.Context(), delivery.SignalRequest{Action: "set", URL: endpoint})
		done <- s
	}()
	select {
	case <-waiting:
	case <-time.After(2 * time.Second):
		t.Fatal("no initial test")
	}
	status, err := d.ChangeSignal(t.Context(), delivery.SignalRequest{Action: "stop"})
	if err != nil || status.Enabled {
		t.Fatal(err)
	}
	select {
	case s := <-done:
		if s.Enabled || !s.Attempt.IsZero() {
			t.Fatal("late result overwrote stop")
		}
	case <-time.After(time.Second):
		t.Fatal("stop did not cancel the signal")
	}
}

func TestSignalTimeout(t *testing.T) {
	d, _ := localReceiver(t, func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-time.After(2 * time.Second):
			t.Error("deadline ignored")
		}
	})
	ctx, cancel := context.WithTimeout(t.Context(), 75*time.Millisecond)
	defer cancel()
	s, err := d.ChangeSignal(ctx, delivery.SignalRequest{Action: "set", URL: endpoint})
	if err != nil || s.Problem != "unreachable" || !s.Accepted.IsZero() {
		t.Fatal("timeout reported as a success", s, err)
	}
}
