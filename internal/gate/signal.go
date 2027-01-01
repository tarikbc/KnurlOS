package gate

import (
	"context"
	"net/http"
	"time"

	"github.com/tarikbc/KnurlOS/internal/delivery"
)

// Signal deliberately persists only the owner's URL. An answer from before
// the last boot is not evidence of a working connection.
type Signal struct {
	gate  *Delivery
	wake  chan struct{}
	after func(time.Duration) <-chan time.Time
	// gate.mu protects all fields below.
	next       time.Time
	generation uint64
	cancel     context.CancelFunc
	receipt    delivery.Receipt
}

func (d *Delivery) signalStatus() delivery.SignalStatus {
	return delivery.SignalStatus{Enabled: d.config.SignalURL != "", Receipt: d.signal.receipt}
}
func (d *Delivery) SignalStatus(context.Context) (delivery.SignalStatus, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.signalStatus(), nil
}

func (d *Delivery) ChangeSignal(ctx context.Context, in delivery.SignalRequest) (delivery.SignalStatus, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed {
		return delivery.SignalStatus{}, delivery.ErrUnavailable
	}
	s := d.signal
	previous := d.config.SignalURL
	next := d.config
	switch in.Action {
	case "set":
		if !validURL(in.URL) {
			return delivery.SignalStatus{}, delivery.ErrInvalid
		}
		next.SignalURL = in.URL
	case "stop":
		next.SignalURL = ""
	case "test":
		if previous == "" {
			return delivery.SignalStatus{}, delivery.ErrUnknown
		}
	default:
		return delivery.SignalStatus{}, delivery.ErrInvalid
	}
	if previous != next.SignalURL {
		if err := d.save(next); err != nil {
			return delivery.SignalStatus{}, err
		}
		s.receipt = delivery.Receipt{}
	}
	s.generation++
	if s.cancel != nil {
		s.cancel()
	}
	select {
	case s.wake <- struct{}{}:
	default:
	}
	if in.Action != "stop" {
		s.send(ctx)
	}
	return d.signalStatus(), nil
}

// Run owns one timer. When disabled it has no timer, no work and no traffic.
func (s *Signal) Run(ctx context.Context) {
	d := s.gate
	for ctx.Err() == nil {
		d.mu.Lock()
		if d.closed {
			d.mu.Unlock()
			return
		}
		// Coalesce settings changes that occurred before this iteration.
		select {
		case <-s.wake:
		default:
		}
		var alarm <-chan time.Time
		if d.config.SignalURL != "" {
			if !s.next.After(d.now()) {
				s.send(ctx)
			}
			if d.config.SignalURL != "" {
				alarm = s.after(max(0, s.next.Sub(d.now())))
			}
		}
		d.mu.Unlock()
		select {
		case <-ctx.Done():
			return
		case <-s.wake:
		case <-alarm:
		}
	}
}

// send enters and returns with the lock held. The network never holds it.
// All accepted times stay distinct from an external warning being delivered.
func (s *Signal) send(ctx context.Context) {
	d := s.gate
	s.generation++
	generation := s.generation
	url := d.config.SignalURL
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	s.cancel = cancel
	now := d.now()
	s.receipt.Attempt = now
	s.next = now.Add(time.Minute)
	d.mu.Unlock()
	problem := d.net.heartbeat(ctx, url)
	cancel()
	d.mu.Lock()
	if generation == s.generation {
		s.cancel = nil
		s.receipt.Problem = problem
		if problem == "" {
			s.receipt.Accepted = d.now()
		}
	}
}

func (out outbound) heartbeat(ctx context.Context, url string) string {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return "rejected"
	}
	request.Header.Set("User-Agent", "")
	response, err := out.client().Do(request)
	if err != nil {
		return "unreachable"
	}
	response.Body.Close()
	return accepted(response.StatusCode)
}
