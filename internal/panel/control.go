package panel

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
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
)

type codeAnswer struct {
	Code  string `json:"code"`
	Owner bool   `json:"owner"`
}

// control answers the command line on the server. Only root can reach it.
func control(s *people.Store) http.Handler {
	calls := http.NewServeMux()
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
	return ask(ctx, runDir, "/code")
}

// AskSetupCode is the same, but it gives no code if an owner exists.
func AskSetupCode(ctx context.Context, runDir string) (code string, owner bool, err error) {
	return ask(ctx, runDir, "/setup-code")
}

func ask(ctx context.Context, runDir, path string) (code string, owner bool, err error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	client := &http.Client{Transport: &http.Transport{
		DisableKeepAlives: true,
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return new(net.Dialer).DialContext(ctx, "unix", filepath.Join(runDir, controlSocket))
		},
	}}
	r, err := http.NewRequestWithContext(ctx, "POST", "http://panel"+path, nil)
	if err != nil {
		return "", false, err
	}
	a, err := client.Do(r)
	if errors.Is(err, fs.ErrPermission) {
		return "", false, ErrNotAdmin
	} else if err != nil {
		return "", false, errors.Join(ErrNoPanel, err)
	}
	defer a.Body.Close()
	var answer codeAnswer
	if err := json.NewDecoder(a.Body).Decode(&answer); err != nil || a.StatusCode != http.StatusOK {
		return "", false, errors.Join(fmt.Errorf("the panel answered %d", a.StatusCode), err)
	}
	return answer.Code, answer.Owner, nil
}
