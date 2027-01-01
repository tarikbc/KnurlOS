package helper

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"strconv"
	"time"

	"github.com/tarikbc/KnurlOS/internal/unit"
	"github.com/tarikbc/KnurlOS/internal/unlock"
)

const openSocket = "/run/knurlos-open.sock"

// AskOpen is also the only request the read helper can forward to the
// isolated root operation. No secret belongs in a path, header or error.
func AskOpen(ctx context.Context, socket, revision string, secret []byte, degraded bool) (op unlock.Progress, err error) {
	c := http.Client{Timeout: askTime, Transport: &http.Transport{DisableKeepAlives: true, DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{Timeout: time.Second}).DialContext(ctx, "unix", socket)
	}}}
	r, err := http.NewRequestWithContext(ctx, "POST", "http://helper/open", bytes.NewReader(secret))
	if err != nil {
		return op, err
	}
	r.Header.Set("X-Owner", strconv.FormatInt(unlock.Owner(ctx), 10))
	r.Header.Set("X-Revision", revision)
	r.Header.Set("X-Degraded", strconv.FormatBool(degraded))
	res, err := c.Do(r)
	if err != nil {
		return op, err
	}
	defer res.Body.Close()
	if res.StatusCode == 409 {
		return op, unlock.ErrStale
	}
	if res.StatusCode != 202 {
		return op, unlock.ErrConfig
	}
	err = json.NewDecoder(io.LimitReader(res.Body, 4096)).Decode(&op)
	return
}

func openRequest(w http.ResponseWriter, r *http.Request, root bool) {
	if r.Method != "POST" || r.URL.Path != "/open" {
		w.WriteHeader(404)
		return
	}
	data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1024))
	defer clear(data)
	rev := r.Header.Get("X-Revision")
	if err != nil || len(rev) != 64 {
		w.WriteHeader(400)
		return
	}
	id, err := strconv.ParseInt(r.Header.Get("X-Owner"), 10, 64)
	if err != nil || id <= 0 {
		w.WriteHeader(400)
		return
	}
	ctx := unlock.WithOwner(r.Context(), id)
	degraded := r.Header.Get("X-Degraded") == "true"
	var op unlock.Progress
	if root {
		op, err = unlock.Open(ctx, rev, data, degraded)
	} else {
		op, err = AskOpen(ctx, openSocket, rev, data, degraded)
	}
	if errors.Is(err, unlock.ErrStale) {
		w.WriteHeader(409)
		return
	}
	if err != nil {
		w.WriteHeader(503)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(202)
	send(w, op)
}

func RunOpener(ctx context.Context) error {
	l, err := unit.Listener()
	if err != nil {
		return err
	}
	defer l.Close()
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { openRequest(w, r, true) })
	server := &http.Server{Handler: h, ReadTimeout: 10 * time.Second, MaxHeaderBytes: 4096}
	server.SetKeepAlivesEnabled(false)
	ended := make(chan error, 1)
	go func() {
		ended <- server.Serve(&door{Listener: l, allow: 0, idle: 5 * time.Second, hangs: unlock.Active})
	}()
	select {
	case err := <-ended:
		if errors.Is(err, errIdle) {
			return nil
		}
		return err
	case <-ctx.Done():
		server.Close()
		return nil
	}
}
