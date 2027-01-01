// Package panel is the part with the people, the sessions, the API and the
// screens. It has no network port: the gate reaches it through a local socket.
package panel

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"path/filepath"
	"time"

	"github.com/tarikbc/KnurlOS/internal/people"
	"github.com/tarikbc/KnurlOS/internal/unit"
	"github.com/tarikbc/KnurlOS/web"
)

const (
	panelSocket = "panel.sock"
	stopTime    = 4 * time.Second
)

// Run serves until ctx ends. The data is in stateDir, the two sockets are in
// runDir. source knows how the server is.
func Run(ctx context.Context, stateDir, runDir string, source Source) error {
	if stateDir == "" || runDir == "" {
		return errors.New("the panel needs STATE_DIRECTORY and RUNTIME_DIRECTORY, which systemd sets")
	}
	store, err := people.Open(filepath.Join(stateDir, "panel.db"))
	if err != nil {
		return err
	}
	defer store.Close()

	screens, err := unit.Listen(filepath.Join(runDir, panelSocket), 0o660) // the gate is in our group
	if err != nil {
		return err
	}
	defer screens.Close()
	commands, err := unit.Listen(filepath.Join(runDir, controlSocket), 0o600)
	if err != nil {
		return err
	}
	defer commands.Close()

	server := &watch{Source: source, store: store}
	if gate, ok := source.Address.(transitionGate); ok {
		observer := newObserver(server, gate)
		observer.events = watchSources
		server.Alerts = observer
		work, stop := context.WithCancel(ctx)
		done := make(chan struct{})
		go func() { defer close(done); _ = observer.Observe(work, observer.live) }()
		defer func() { stop(); <-done }()
	}
	servers := []*http.Server{
		newServerFor(handler(store, people.NewLimiter(), server, web.Files())),
		newServerFor(control(store, server)),
	}
	ended := make(chan error, len(servers))
	for i, l := range []net.Listener{screens, commands} {
		go func() { ended <- servers[i].Serve(l) }()
	}
	if err := unit.Ready(); err != nil {
		slog.Warn("systemd does not hear us", "error", err)
	}

	select {
	case err := <-ended:
		return err
	case <-ctx.Done():
	}
	// Requests that run now may end, but not forever.
	last, cancel := context.WithTimeout(context.Background(), stopTime)
	defer cancel()
	for _, s := range servers {
		if s.Shutdown(last) != nil {
			s.Close()
		}
	}
	return nil
}

func newServerFor(h http.Handler) *http.Server {
	return &http.Server{Handler: h, ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 2 * time.Minute}
}
