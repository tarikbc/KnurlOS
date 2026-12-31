// Command knurlos is the whole server program. The first argument says which
// part of it runs.
package main

import (
	"fmt"
	"io"
	"os"
)

// version is set by the build.
var version = "dev"

type mode struct {
	name, about string
	run         func(out, errs io.Writer) int
}

func modes() []mode {
	return []mode{
		{"version", "show the version", func(out, _ io.Writer) int {
			fmt.Fprintln(out, version)
			return 0
		}},
	}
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
