// Truth asks a server the same questions as KnurlOS, but with the programs that a
// person uses, and compares the answers. It shares no code with the panel.
//
//	truth               one look. It ends with 1 if something is different
//	truth watch FILE    a look every 10 minutes. Each one is a line in FILE
//	truth report FILE   "1008 looks, 0 differences", or all differences
//
// It needs root, and it changes nothing on the server.
package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strings"
	"time"
)

func main() {
	what, file := "", ""
	if len(os.Args) > 1 {
		what = os.Args[1]
	}
	if len(os.Args) > 2 {
		file = os.Args[2]
	}
	var err error
	switch {
	case what == "" && file == "":
		one := compare(6 * time.Second)
		fmt.Println(one)
		if len(one.Differences) > 0 {
			os.Exit(1)
		}
	case what == "watch" && file != "":
		err = watch(file)
	case what == "report" && file != "":
		err = report(file)
	default:
		err = fmt.Errorf("use: truth, truth watch FILE or truth report FILE")
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
}

// result is one look.
type result struct {
	Time        time.Time
	Findings    []string // what KnurlOS said, so a person can check it later
	Differences []string
}

func (r result) String() string {
	text := fmt.Sprintf("%d differences", len(r.Differences))
	for _, d := range r.Differences {
		text += "\n  " + d
	}
	return text
}

// compare looks two times if something is different. The two questions are not at
// the same moment, so only what stays different counts.
func compare(again time.Duration) result {
	first := look()
	if len(first.Differences) == 0 {
		return first
	}
	time.Sleep(again)
	second := look()
	second.Differences = slices.DeleteFunc(second.Differences, func(d string) bool {
		about, _, _ := strings.Cut(d, ": ")
		return !slices.ContainsFunc(first.Differences, func(f string) bool { return strings.HasPrefix(f, about+": ") })
	})
	return second
}

func watch(file string) error {
	for {
		line, err := json.Marshal(compare(65 * time.Second)) // the panel keeps the health of a disk for a minute
		if err != nil {
			return err
		}
		f, err := os.OpenFile(file, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
		if err != nil {
			return err
		}
		if _, err = f.Write(append(line, '\n')); err == nil {
			err = f.Close()
		}
		if err != nil {
			return err
		}
		time.Sleep(10 * time.Minute)
	}
}

func report(file string) error {
	f, err := os.Open(file)
	if err != nil {
		return err
	}
	defer f.Close()
	looks, differences, findings := 0, 0, map[string]int{}
	var from, last time.Time
	longest := time.Duration(0)
	lines := bufio.NewScanner(f)
	lines.Buffer(nil, 1<<20)
	for lines.Scan() {
		var r result
		if err := json.Unmarshal(lines.Bytes(), &r); err != nil {
			return fmt.Errorf("line %d: %w", looks+1, err)
		}
		if looks++; looks == 1 {
			from, last = r.Time, r.Time
		}
		longest, last = max(longest, r.Time.Sub(last)), r.Time
		differences += len(r.Differences)
		for _, d := range r.Differences {
			fmt.Println(r.Time.Format(time.DateTime), d)
		}
		for _, k := range r.Findings {
			findings[k]++
		}
	}
	for k, n := range findings {
		fmt.Printf("KnurlOS said %q in %d looks\n", k, n)
	}
	fmt.Printf("%d looks, %d differences\n", looks, differences)
	fmt.Printf("%s to %s, the longest time without a look: %s\n", from.Format(time.DateTime), last.Format(time.DateTime), longest.Round(time.Minute))
	return lines.Err()
}

/* ---------- The other way to ask ---------- */

// ask runs a program as a person types it. Each word is one argument.
func ask(name string, args ...string) (string, error) {
	c := exec.Command(name, args...)
	c.Env = append(os.Environ(), "LC_ALL=C")
	c.WaitDelay = time.Second
	stop := time.AfterFunc(30*time.Second, func() { c.Process.Kill() })
	defer stop.Stop()
	out, err := c.Output()
	if err != nil {
		err = fmt.Errorf("%s: %w", name, err)
	}
	return string(out), err
}

// running says if a service runs, without a word to its socket: that would start it.
func running(service string) bool {
	out, _ := ask("systemctl", "is-active", service)
	return strings.TrimSpace(out) == "active"
}
