package address

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"time"

	"github.com/tarikbc/KnurlOS/internal/delivery"
)

// SocketName is the socket where the gate answers the panel, in the run folder of
// the gate.
const SocketName = "control.sock"

var errorNames = map[string]error{"invalid_destination": delivery.ErrInvalid, "not_found": delivery.ErrUnknown, "unavailable": delivery.ErrUnavailable, "domain_wrong": ErrDomain, "token_form": ErrToken, "no_network": ErrReach, "no_address": ErrNone}

// Handler answers the panel. Only the panel can open the socket.
func Handler(a *Address, services ...delivery.Service) http.Handler {
	send := func(w http.ResponseWriter, v any, err error) {
		w.Header().Set("Content-Type", "application/json")
		if err != nil {
			name := "internal"
			w.WriteHeader(http.StatusBadRequest)
			for n, e := range errorNames {
				if errors.Is(err, e) {
					name = n
				}
			}
			v = map[string]string{"error": name}
		}
		json.NewEncoder(w).Encode(v)
	}
	calls := http.NewServeMux()
	calls.HandleFunc("GET /address", func(w http.ResponseWriter, _ *http.Request) { send(w, a.Status(), nil) })
	calls.HandleFunc("POST /address", func(w http.ResponseWriter, r *http.Request) {
		var s Setting
		if json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&s) != nil {
			send(w, nil, ErrDomain)
			return
		}
		send(w, nil, a.Set(r.Context(), s))
	})
	calls.HandleFunc("POST /address/again", func(w http.ResponseWriter, r *http.Request) {
		send(w, nil, a.Again(r.Context(), r.URL.Query().Get("take")))
	})
	calls.HandleFunc("DELETE /address", func(w http.ResponseWriter, r *http.Request) {
		left, err := a.Stop(r.Context())
		send(w, append([]string{}, left...), err)
	})
	if len(services) > 0 && services[0] != nil {
		deliveryRoutes(calls, services[0], send)
	}
	return calls
}

// Remote is the address as the panel sees it: through the socket of the gate.
type Remote struct{ client *http.Client }

// At gives the address behind a socket.
func At(socket string) *Remote {
	return &Remote{&http.Client{Timeout: leaveTime + 5*time.Second, Transport: &http.Transport{
		DisableKeepAlives: true,
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{Timeout: time.Second}).DialContext(ctx, "unix", socket)
		},
	}}}
}

// call never puts what it sends into an error, because that can be the token.
func (r *Remote) call(ctx context.Context, method, path string, in, out any) error {
	body, err := json.Marshal(in)
	if err != nil {
		return err
	}
	q, err := http.NewRequestWithContext(ctx, method, "http://gate"+path, bytes.NewReader(body))
	if err != nil {
		return err
	}
	a, err := r.client.Do(q)
	if err != nil {
		return fmt.Errorf("the gate: %w", err)
	}
	defer a.Body.Close()
	text, err := io.ReadAll(io.LimitReader(a.Body, 1<<20))
	if err != nil {
		return fmt.Errorf("the gate: %w", err)
	}
	if a.StatusCode == http.StatusOK {
		if out == nil {
			return nil
		}
		return json.Unmarshal(text, out)
	}
	var said struct{ Error string }
	json.Unmarshal(text, &said)
	if err := errorNames[said.Error]; err != nil {
		return err
	}
	return fmt.Errorf("the gate answered %s", a.Status)
}

func (r *Remote) Status(ctx context.Context) (s Status, err error) {
	err = r.call(ctx, http.MethodGet, "/address", nil, &s)
	return s, err
}

func (r *Remote) Set(ctx context.Context, s Setting) error {
	return r.call(ctx, http.MethodPost, "/address", s, nil)
}

func (r *Remote) Again(ctx context.Context, take string) error {
	path := "/address/again"
	if take != "" {
		path += "?take=" + url.QueryEscape(take)
	}
	return r.call(ctx, http.MethodPost, path, nil, nil)
}

func (r *Remote) Stop(ctx context.Context) (left []string, err error) {
	err = r.call(ctx, http.MethodDelete, "/address", nil, &left)
	return left, err
}
