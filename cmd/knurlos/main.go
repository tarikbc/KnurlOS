// Command knurlos is the whole server program. The first argument says which
// part of it runs.
package main

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/netip"
	"os"
	"os/signal"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"

	"github.com/tarikbc/KnurlOS/internal/address"
	"github.com/tarikbc/KnurlOS/internal/gate"
	"github.com/tarikbc/KnurlOS/internal/helper"
	"github.com/tarikbc/KnurlOS/internal/home"
	"github.com/tarikbc/KnurlOS/internal/panel"
	"github.com/tarikbc/KnurlOS/internal/storage"
	"github.com/tarikbc/KnurlOS/internal/unit"
	"github.com/tarikbc/KnurlOS/internal/welcome"
	"github.com/tarikbc/KnurlOS/words"
)

// version is set by the build.
var version = "dev"

const (
	panelUser  = "knurlos"
	runDir     = "/run/knurlos" // of the panel
	gateRunDir = "/run/knurlos-gate"
	securePort = 443
	plainPort  = 80
)

var (
	gateFile  = "/etc/knurlos/gate.env" // systemd gives it to the gate
	gateState = "/var/lib/knurlos-gate"

	helperSocket = helper.Socket
)

type mode struct {
	name, about string
	run         func(out, errs io.Writer) int
}

func modes() []mode {
	return []mode{
		{"panel", "run the panel (systemd starts this)", func(_, errs io.Writer) int {
			return serve(errs, func(ctx context.Context) error {
				return panel.Run(ctx, os.Getenv("STATE_DIRECTORY"), os.Getenv("RUNTIME_DIRECTORY"), panel.Sockets(helperSocket, filepath.Join(gateRunDir, address.SocketName)))
			})
		}},
		{"gate", "open the panel to the home network (systemd starts this)", func(_, errs io.Writer) int {
			return serve(errs, func(ctx context.Context) error {
				port, err := gatePort(os.Getenv("KNURLOS_PORT"))
				if err != nil {
					return err
				}
				return gate.Run(ctx, gate.Config{
					StateDir: os.Getenv("STATE_DIRECTORY"), RunDir: os.Getenv("RUNTIME_DIRECTORY"), PanelSocket: filepath.Join(runDir, "panel.sock"),
					Port: port, PlainPort: plainPort, Address: addressConfig(os.Getenv),
				})
			})
		}},
		{"care", "run scheduled disk checks (systemd starts this)", func(_, errs io.Writer) int { return serve(errs, storage.RunCare) }},
		{"storage", "run a reviewed disk operation (systemd starts this)", func(_, errs io.Writer) int { return serve(errs, helper.RunStorage) }},
		{"volume-worker", "inspect a file system in a private mount namespace", func(_, _ io.Writer) int { return storage.RunVolumeWorker() }},
		{"open", "open registered disks (systemd starts this)", func(_, errs io.Writer) int { return serve(errs, helper.RunOpener) }},
		{"helper", "read the disks, the apps and the jobs (systemd starts this)", func(_, errs io.Writer) int {
			return serve(errs, runHelper)
		}},
		{"code", "make a code for the setup or for a forgotten password", code},
		{"welcome", "show the address of the panel, and the code for the setup", showWelcome},
		{"status", "show all that the panel knows about the server, as JSON", status},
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

func runHelper(ctx context.Context) error {
	l, err := unit.Listener()
	if err != nil {
		return err
	}
	who, err := user.Lookup(panelUser)
	if err != nil {
		return err
	}
	id, err := strconv.ParseUint(who.Uid, 10, 32)
	if err != nil {
		return err
	}
	return helper.Run(ctx, l, uint32(id))
}

// gatePort is 443, or the value of KNURLOS_PORT.
func gatePort(value string) (int, error) {
	value = strings.TrimSpace(value)
	if value == "" {
		return securePort, nil
	}
	port, err := strconv.Atoi(value)
	if err != nil || port < 1 || port > 65535 || port == plainPort {
		return 0, fmt.Errorf("KNURLOS_PORT=%s cannot be the port. Use a number from 1 to 65535, but not %d", value, plainPort)
	}
	return port, nil
}

// addressConfig reads the two settings for the safe address. A value that is not
// good must not close the gate, so it only goes to the log.
func addressConfig(env func(string) string) (c address.Config) {
	if value := strings.TrimSpace(env("KNURLOS_ADDRESS")); value != "" {
		a, err := netip.ParseAddr(value)
		if err == nil && a.Is4() {
			c.Home = a
		} else {
			slog.Error("KNURLOS_ADDRESS is not an address such as 192.168.1.20, so I do not use it", "value", value)
		}
	}
	// For tests: the test service of Let's Encrypt gives certificates that no browser trusts.
	if value := strings.TrimSpace(env("KNURLOS_ACME")); strings.HasPrefix(value, "https://") {
		c.Directory = value
	} else if value != "" {
		slog.Error("KNURLOS_ACME must start with https://, so I do not use it", "value", value)
	}
	return c
}

// noAnswer says why the panel gave no answer, and gives the result of the command.
func noAnswer(errs io.Writer, command string, err error) int {
	switch {
	case errors.Is(err, panel.ErrNotAdmin):
		fmt.Fprintln(errs, words.T("cli.noadmin", "command", "sudo knurlos "+command))
	case errors.Is(err, panel.ErrNoPanel):
		fmt.Fprintln(errs, words.T("cli.nopanel"))
	case errors.Is(err, panel.ErrNoHelper):
		fmt.Fprintln(errs, words.T("cli.nohelper"))
	default:
		fmt.Fprintln(errs, err)
	}
	return 1
}

func code(out, errs io.Writer) int {
	code, owner, err := panel.AskCode(context.Background(), cmp.Or(os.Getenv("RUNTIME_DIRECTORY"), runDir))
	if err != nil {
		return noAnswer(errs, "code", err)
	}
	fmt.Fprintln(out, words.T("cli.code", "code", code))
	if owner {
		fmt.Fprintln(out, words.T("cli.code.reset"))
	} else {
		fmt.Fprintln(out, words.T("cli.code.setup"))
	}
	return 0
}

// status is for scripts. The page gets the same.
func status(out, errs io.Writer) int {
	text, err := panel.AskServer(context.Background(), cmp.Or(os.Getenv("RUNTIME_DIRECTORY"), runDir))
	if err != nil {
		return noAnswer(errs, "status", err)
	}
	var lines bytes.Buffer
	if err := json.Indent(&lines, bytes.TrimSpace(text), "", "  "); err != nil {
		fmt.Fprintln(errs, err)
		return 1
	}
	fmt.Fprintln(out, lines.String())
	return 0
}

// showWelcome is the end of the installation. The owner can also type it later.
func showWelcome(out, errs io.Writer) int {
	ctx := context.Background()
	code, _, err := panel.AskSetupCode(ctx, cmp.Or(os.Getenv("RUNTIME_DIRECTORY"), runDir))
	if err != nil {
		return noAnswer(errs, "welcome", err)
	}
	setting, err := welcome.PortSetting(gateFile)
	if err != nil {
		fmt.Fprintln(errs, err)
		return 1
	}
	port, err := gatePort(setting)
	if err != nil {
		fmt.Fprintln(errs, err)
		return 1
	}
	problem := ""
	switch err := welcome.Check(ctx, port, gateState); {
	case errors.Is(err, welcome.ErrPortInUse):
		problem = welcome.PortInUse(port)
	case errors.Is(err, welcome.ErrNoGate):
		fmt.Fprintln(errs, words.T("cli.nogate"))
		return 1
	case err != nil:
		fmt.Fprintln(errs, err)
		return 1
	}
	addrs, err := home.Addresses()
	if err != nil {
		fmt.Fprintln(errs, err)
		return 1
	}
	fmt.Fprint(out, welcome.Text(addrs, port, code, problem))
	if problem != "" || len(addrs) == 0 {
		return 1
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
