// Command knurlos is the whole server program. The first argument says which
// part of it runs.
package main

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"

	"github.com/tarikbc/KnurlOS/internal/gate"
	"github.com/tarikbc/KnurlOS/internal/panel"
	"github.com/tarikbc/KnurlOS/words"
)

// version is set by the build.
var version = "dev"

const (
	runDir     = "/run/knurlos" // of the panel. The unit of the gate has no run folder of its own.
	securePort = 443
	plainPort  = 80
)

type mode struct {
	name, about string
	run         func(out, errs io.Writer) int
}

func modes() []mode {
	return []mode{
		{"panel", "run the panel (systemd starts this)", func(_, errs io.Writer) int {
			return serve(errs, func(ctx context.Context) error {
				return panel.Run(ctx, os.Getenv("STATE_DIRECTORY"), os.Getenv("RUNTIME_DIRECTORY"))
			})
		}},
		{"gate", "open the panel to the home network (systemd starts this)", func(_, errs io.Writer) int {
			return serve(errs, func(ctx context.Context) error {
				port, err := gatePort()
				if err != nil {
					return err
				}
				return gate.Run(ctx, gate.Config{
					StateDir: os.Getenv("STATE_DIRECTORY"), PanelSocket: filepath.Join(runDir, "panel.sock"),
					Port: port, PlainPort: plainPort,
				})
			})
		}},
		{"code", "make a code for the setup or for a forgotten password", code},
		{"version", "show the version", func(out, _ io.Writer) int {
			fmt.Fprintln(out, version)
			return 0
		}},
	}
}

// serve runs a service until systemd stops it.
func serve(errs io.Writer, run func(context.Context) error) int {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, os.Interrupt)
	defer stop()
	if err := run(ctx); err != nil {
		fmt.Fprintln(errs, err)
		return 1
	}
	return 0
}

// gatePort is 443, or what the owner set in /etc/knurlos/gate.env.
func gatePort() (int, error) {
	value := strings.TrimSpace(os.Getenv("KNURLOS_PORT"))
	if value == "" {
		return securePort, nil
	}
	port, err := strconv.Atoi(value)
	if err != nil || port < 1 || port > 65535 || port == plainPort {
		return 0, fmt.Errorf("KNURLOS_PORT=%s cannot be the port. Use a number from 1 to 65535, but not %d", value, plainPort)
	}
	return port, nil
}

func code(out, errs io.Writer) int {
	code, owner, err := panel.AskCode(context.Background(), cmp.Or(os.Getenv("RUNTIME_DIRECTORY"), runDir))
	switch {
	case errors.Is(err, panel.ErrNotAdmin):
		fmt.Fprintln(errs, words.T("cli.noadmin"))
		return 1
	case errors.Is(err, panel.ErrNoPanel):
		fmt.Fprintln(errs, words.T("cli.nopanel"))
		return 1
	case err != nil:
		fmt.Fprintln(errs, err)
		return 1
	}
	fmt.Fprintln(out, words.T("cli.code", "code", code))
	if owner {
		fmt.Fprintln(out, words.T("cli.code.reset"))
	} else {
		fmt.Fprintln(out, words.T("cli.code.setup"))
	}
	return 0
}

func start(args []string, out, errs io.Writer) int {
	if len(args) == 1 {
		for _, m := range modes() {
			if m.name == args[0] {
				return m.run(out, errs)
			}
		}
	}
	fmt.Fprintln(errs, "knurlos <mode>")
	for _, m := range modes() {
		fmt.Fprintf(errs, "  %-10s%s\n", m.name, m.about)
	}
	return 2
}

func main() { os.Exit(start(os.Args[1:], os.Stdout, os.Stderr)) }
