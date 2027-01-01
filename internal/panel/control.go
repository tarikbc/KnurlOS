package panel

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"path/filepath"
	"time"

	"github.com/tarikbc/KnurlOS/internal/people"
)

const controlSocket = "control.sock"

var (
	ErrNoPanel  = errors.New("the panel does not run")
	ErrNotAdmin = errors.New("this needs the rights of the administrator")
	ErrNoHelper = errors.New("the helper does not answer")
)

type codeAnswer struct {
	Code  string `json:"code"`
	Owner bool   `json:"owner"`
}

// control answers the command line on the server. Only root can reach it.
func control(s *people.Store, server *watch) http.Handler {
	calls := http.NewServeMux()
	calls.HandleFunc("GET /server", func(w http.ResponseWriter, r *http.Request) {
		v, err := server.view(r.Context())
		if err != nil {
			fail(w, r, err)
			return
		}
		send(w, http.StatusOK, v)
	})
	// always is false for a code that is only for the setup.
	give := func(w http.ResponseWriter, r *http.Request, always bool) error {
		has, err := s.HasOwner(r.Context())
		if err != nil {
			return err
		}
		answer := codeAnswer{Owner: has}
		if always || !has {
			if answer.Code, err = s.NewCode(r.Context()); err != nil {
				return err
			}
		}
		send(w, http.StatusOK, answer)
		return nil
	}
	for path, always := range map[string]bool{"/code": true, "/setup-code": false} {
		calls.HandleFunc("POST "+path, func(w http.ResponseWriter, r *http.Request) {
			if err := give(w, r, always); err != nil {
				slog.Error("no new code", "error", err)
				send(w, http.StatusInternalServerError, failure{Error: "internal"})
			}
		})
	}
	return calls
}

// AskCode asks the running panel for a new code. It also says if an owner
// exists.
func AskCode(ctx context.Context, runDir string) (code string, owner bool, err error) {
	return askCode(ctx, runDir, "/code")
}

// AskSetupCode is the same, but it gives no code if an owner exists.
func AskSetupCode(ctx context.Context, runDir string) (code string, owner bool, err error) {
	return askCode(ctx, runDir, "/setup-code")
}

func askCode(ctx context.Context, runDir, path string) (code string, owner bool, err error) {
	status, text, err := ask(ctx, runDir, "POST", path)
	if err != nil {
		return "", false, err
	}
	var answer codeAnswer
	if err := json.Unmarshal(text, &answer); err != nil || status != http.StatusOK {
		return "", false, errors.Join(fmt.Errorf("the panel answered %d", status), err)
	}
	return answer.Code, answer.Owner, nil
}

// AskServer gives the JSON of GET /api/server, for scripts of the administrator.
func AskServer(ctx context.Context, runDir string) ([]byte, error) {
	status, text, err := ask(ctx, runDir, "GET", "/server")
	switch {
	case err != nil:
		return nil, err
	case status == http.StatusServiceUnavailable:
		return nil, ErrNoHelper
	case status != http.StatusOK:
		return nil, fmt.Errorf("the panel answered %d", status)
	}
	return text, nil
}

// ask sends one question to the running panel.
func ask(ctx context.Context, runDir, method, path string) (status int, text []byte, err error) {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second) // the panel can wait for the helper
	defer cancel()
	client := &http.Client{Transport: &http.Transport{
		DisableKeepAlives: true,
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return new(net.Dialer).DialContext(ctx, "unix", filepath.Join(runDir, controlSocket))
		},
	}}
	r, err := http.NewRequestWithContext(ctx, method, "http://panel"+path, nil)
	if err != nil {
		return 0, nil, err
	}
	a, err := client.Do(r)
	if errors.Is(err, fs.ErrPermission) {
		return 0, nil, ErrNotAdmin
	} else if err != nil {
		return 0, nil, errors.Join(ErrNoPanel, err)
	}
	defer a.Body.Close()
	text, err = io.ReadAll(a.Body)
	return a.StatusCode, text, err
}
