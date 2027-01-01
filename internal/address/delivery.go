package address

import (
	"context"
	"encoding/json"
	"net/http"

	"github.com/tarikbc/KnurlOS/internal/delivery"
)

// The control socket has no free-form URL, email body or command. Destination
// settings and notifications use different operations and request types.
func deliveryRoutes(calls *http.ServeMux, d delivery.Service, send func(http.ResponseWriter, any, error)) {
	read := func(w http.ResponseWriter, r *http.Request, out any) bool {
		if json.NewDecoder(http.MaxBytesReader(w, r.Body, 32<<10)).Decode(out) != nil {
			send(w, nil, delivery.ErrInvalid)
			return false
		}
		return true
	}
	calls.HandleFunc("GET /alerts", func(w http.ResponseWriter, r *http.Request) { v, err := d.Alerts(r.Context()); send(w, v, err) })
	if replay, ok := d.(interface {
		ReplayStatus(context.Context) (delivery.Replay, error)
	}); ok {
		calls.HandleFunc("GET /alerts/replay", func(w http.ResponseWriter, r *http.Request) {
			v, err := replay.ReplayStatus(r.Context())
			send(w, v, err)
		})
	}
	calls.HandleFunc("GET /alerts/enabled", func(w http.ResponseWriter, r *http.Request) { v, err := d.AlertsEnabled(r.Context()); send(w, v, err) })
	calls.HandleFunc("POST /alerts/change", func(w http.ResponseWriter, r *http.Request) {
		var in changeRequest
		if !read(w, r, &in) {
			return
		}
		v, err := d.ChangeAlert(r.Context(), in.Action, in.Settings)
		send(w, v, err)
	})
	calls.HandleFunc("POST /alerts/deliver", func(w http.ResponseWriter, r *http.Request) {
		var in delivery.Change
		if !read(w, r, &in) {
			return
		}
		send(w, nil, d.Deliver(r.Context(), in))
	})
	calls.HandleFunc("GET /signal", func(w http.ResponseWriter, r *http.Request) { v, err := d.SignalStatus(r.Context()); send(w, v, err) })
	calls.HandleFunc("POST /signal", func(w http.ResponseWriter, r *http.Request) {
		var in delivery.SignalRequest
		if !read(w, r, &in) {
			return
		}
		v, err := d.ChangeSignal(r.Context(), in)
		send(w, v, err)
	})
}

type changeRequest struct {
	Action   string
	Settings delivery.Request
}

var _ delivery.Service = (*Remote)(nil)

func (r *Remote) Alerts(ctx context.Context) (status delivery.Status, err error) {
	err = r.call(ctx, http.MethodGet, "/alerts", nil, &status)
	return
}
func (r *Remote) AlertsEnabled(ctx context.Context) (enabled bool, err error) {
	err = r.call(ctx, http.MethodGet, "/alerts/enabled", nil, &enabled)
	return
}
func (r *Remote) ChangeAlert(ctx context.Context, action string, in delivery.Request) (ch delivery.Channel, err error) {
	err = r.call(ctx, http.MethodPost, "/alerts/change", changeRequest{action, in}, &ch)
	return
}
func (r *Remote) Deliver(ctx context.Context, change delivery.Change) error {
	return r.call(ctx, http.MethodPost, "/alerts/deliver", change, nil)
}
func (r *Remote) SignalStatus(ctx context.Context) (status delivery.SignalStatus, err error) {
	err = r.call(ctx, http.MethodGet, "/signal", nil, &status)
	return
}
func (r *Remote) ChangeSignal(ctx context.Context, in delivery.SignalRequest) (status delivery.SignalStatus, err error) {
	err = r.call(ctx, http.MethodPost, "/signal", in, &status)
	return
}

func (r *Remote) ReplayStatus(ctx context.Context) (status delivery.Replay, err error) {
	err = r.call(ctx, http.MethodGet, "/alerts/replay", nil, &status)
	return
}
