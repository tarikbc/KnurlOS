package helper

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"time"

	"github.com/tarikbc/KnurlOS/internal/storage"
	"github.com/tarikbc/KnurlOS/internal/unit"
)

const storageSocket = "/run/knurlos-storage.sock"

func AskStorage(ctx context.Context, socket string, in storage.Request) (storage.Result, error) {
	var v storage.Result
	wait := 4 * time.Second
	switch in.Op {
	case "preview", "reveal", "testpaper", "recheck":
		wait = 60 * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, wait)
	defer cancel()
	body, err := json.Marshal(in)
	if err != nil {
		return v, err
	}
	defer clear(body)
	req, err := http.NewRequestWithContext(ctx, "POST", "http://helper/storage", bytes.NewReader(body))
	if err != nil {
		return v, err
	}
	client := http.Client{Transport: &http.Transport{DisableKeepAlives: true, DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{Timeout: time.Second}).DialContext(ctx, "unix", socket)
	}}}
	res, err := client.Do(req)
	if err != nil {
		return v, err
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		return v, ErrUnknown
	}
	err = json.NewDecoder(io.LimitReader(res.Body, 2<<20)).Decode(&v)
	return v, err
}
func storageRoute(w http.ResponseWriter, r *http.Request, fn func(context.Context, storage.Request) (storage.Result, error)) {
	if r.Method != "POST" || r.URL.Path != "/storage" {
		w.WriteHeader(404)
		return
	}
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 48<<10))
	d.DisallowUnknownFields()
	var in storage.Request
	defer in.Clear()
	if d.Decode(&in) != nil || d.Decode(new(any)) != io.EOF || in.Actor < 1 || len(in.Intent.Units) > 0 || len(in.Secret) > 1024 || len(in.Next) > 1024 || len(in.Paper) > 48 {
		w.WriteHeader(400)
		return
	}
	switch in.Op {
	case "resume", "recheck", "scan", "preview", "plan", "confirm", "job", "reveal", "testpaper":
	default:
		w.WriteHeader(400)
		return
	}
	v, err := fn(r.Context(), in)
	if err != nil {
		w.WriteHeader(503)
		return
	}
	send(w, v)
}
func RunStorage(ctx context.Context) error {
	l, err := unit.Listener()
	if err != nil {
		return err
	}
	defer l.Close()
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		storageRoute(w, r, func(ctx context.Context, in storage.Request) (storage.Result, error) {
			return storage.Serve(ctx, in), nil
		})
	})
	server := &http.Server{Handler: h, ReadTimeout: 10 * time.Second, MaxHeaderBytes: 4096}
	server.SetKeepAlivesEnabled(false)
	ended := make(chan error, 1)
	go func() {
		ended <- server.Serve(&door{Listener: l, allow: 0, idle: 5 * time.Second, hangs: storage.Active})
	}()
	select {
	case err := <-ended:
		if errors.Is(err, errIdle) {
			return nil
		}
		return err
	case <-ctx.Done():
		return server.Close()
	}
}
