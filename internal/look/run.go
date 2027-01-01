package look

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"sync"
	"time"
)

// left are the programs that did not end, also not after a kill. A disk that dies
// can hold a program like this for hours. No second one starts behind it.
var left struct {
	sync.Mutex
	commands map[string]bool
}

// Hangs says that a program of ours does not end.
func Hangs() bool {
	left.Lock()
	defer left.Unlock()
	return len(left.commands) > 0
}

func killNow(p *os.Process) { p.Kill() }

var kill = killNow

// run starts a program, never through a shell, and waits for it as long as ctx
// allows. A result that is not 0 is no error: see the number.
func run(ctx context.Context, name string, args ...string) (out []byte, number int, err error) {
	command := name + " " + strings.Join(args, " ")
	left.Lock()
	hangs := left.commands[command]
	left.Unlock()
	if hangs {
		return nil, 0, fmt.Errorf("the last %s still hangs: %w", name, context.DeadlineExceeded)
	}

	var stdout, stderr bytes.Buffer
	cmd := exec.Command(name, args...)
	cmd.Env = append(os.Environ(), "LC_ALL=C", "TZ=UTC") // words and times that a program can read
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	cmd.WaitDelay = time.Second
	if err := cmd.Start(); err != nil {
		return nil, 0, err
	}
	done, ended := make(chan error, 1), false
	go func() {
		err := cmd.Wait()
		left.Lock()
		ended = true
		delete(left.commands, command)
		left.Unlock()
		done <- err
	}()
	select {
	case err = <-done:
	case <-ctx.Done():
		kill(cmd.Process)
		select {
		case <-done:
		case <-time.After(200 * time.Millisecond):
			left.Lock()
			if !ended {
				if left.commands == nil {
					left.commands = map[string]bool{}
				}
				left.commands[command] = true
			}
			left.Unlock()
		}
		return nil, 0, fmt.Errorf("%s: %w", name, ctx.Err())
	}
	if exit := (*exec.ExitError)(nil); err != nil && !errors.As(err, &exit) {
		return nil, 0, fmt.Errorf("%s: %w", name, err)
	}
	if number = cmd.ProcessState.ExitCode(); number != 0 && stdout.Len() == 0 {
		err = fmt.Errorf("%s ended with %d: %s", name, number, strings.TrimSpace(stderr.String()))
	} else {
		err = nil
	}
	return stdout.Bytes(), number, err
}

// output is run for a program where only 0 is good.
func output(ctx context.Context, name string, args ...string) ([]byte, error) {
	out, number, err := run(ctx, name, args...)
	if err == nil && number != 0 {
		err = fmt.Errorf("%s ended with %d", name, number)
	}
	return out, err
}

/* ---------- Lines of a log ---------- */

const (
	logLines  = 50
	logLetter = 300
	logBytes  = 1 << 20
)

// Colours and other orders for a terminal, and its title.
var orders = regexp.MustCompile("\x1b(\\[[0-?]*[ -/]*[@-~]|\\][^\x07\x1b]*(\x07|\x1b\\\\)?|[@-Z\\\\^_])")

// tidy gives the last lines of a log as plain text.
func tidy(text string) []string {
	lines := []string{}
	for line := range strings.Lines(strings.ToValidUTF8(text, "\uFFFD")) {
		line = strings.TrimRight(line, "\r\n")
		line = line[strings.LastIndexByte(line, '\r')+1:] // a progress bar writes over itself
		line = strings.Map(func(r rune) rune {
			if r < ' ' && r != '\t' || r == 0x7f {
				return -1
			}
			return r
		}, orders.ReplaceAllString(line, ""))
		if strings.TrimSpace(line) == "" {
			continue
		}
		if letters := []rune(line); len(letters) > logLetter {
			line = string(letters[:logLetter]) + "…"
		}
		lines = append(lines, line)
	}
	return lines[max(0, len(lines)-logLines):]
}
