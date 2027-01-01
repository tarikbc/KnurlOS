package helper

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"time"

	"github.com/tarikbc/KnurlOS/internal/look"
	"github.com/tarikbc/KnurlOS/internal/unlock"
)

// Socket is where systemd listens for the helper.
const Socket = "/run/knurlos-helper.sock"

// ErrUnknown is for an app or a job that the helper did not see.
var ErrUnknown = errors.New("there is no such app or job")

// Ask gives all facts about the server. This is what the panel calls.
func Ask(ctx context.Context, socket string) (f look.Facts, err error) {
	err = ask(ctx, socket, "/look", &f)
	return f, err
}

// AskLog gives the last lines of an app or a job. kind is "app" or "job". The
// lines can have secrets: never keep them, and never write them to our own log.
func AskLog(ctx context.Context, socket, kind, id string) (lines []string, err error) {
	err = ask(ctx, socket, "/log?"+url.Values{kind: {id}}.Encode(), &lines)
	return lines, err
}

// askTime is longer than the longest answer, because the helper can have to start.
// The page waits longer than this, so it gets the reason.
const askTime = 2*waitTime + 1500*time.Millisecond

func ask(ctx context.Context, socket, path string, into any) error {
	ctx, cancel := context.WithTimeout(ctx, askTime)
	defer cancel()
	client := &http.Client{Transport: &http.Transport{
		DisableKeepAlives: true, // the helper can end between two questions
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{Timeout: time.Second}).DialContext(ctx, "unix", socket)
		},
	}}
	r, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://helper"+path, nil)
	if err != nil {
		return err
	}
	a, err := client.Do(r)
	if err != nil {
		return fmt.Errorf("the helper: %w", err)
	}
	defer a.Body.Close()
	switch a.StatusCode {
	case http.StatusOK:
		return json.NewDecoder(io.LimitReader(a.Body, 16<<20)).Decode(into)
	case http.StatusNotFound:
		return ErrUnknown
	default:
		return fmt.Errorf("the helper answered %s", a.Status)
	}
}

func AskUnlock(ctx context.Context, socket string) (p unlock.Plan, err error) {
	err = ask(ctx, socket, "/unlock", &p)
	return
}
