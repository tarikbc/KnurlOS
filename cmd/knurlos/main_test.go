package main

import (
	"bytes"
	"strings"
	"testing"
)

func run(t *testing.T, args ...string) (code int, out, errs string) {
	t.Helper()
	var o, e bytes.Buffer
	code = start(args, &o, &e)
	return code, o.String(), e.String()
}

func TestVersion(t *testing.T) {
	old := version
	version = "1.2.3"
	defer func() { version = old }()
	if code, out, _ := run(t, "version"); code != 0 || out != "1.2.3\n" {
		t.Fatalf("code %d, out %q", code, out)
	}
}

func TestUnknownModeShowsTheModes(t *testing.T) {
	for _, args := range [][]string{{}, {"nonsense"}} {
		code, out, errs := run(t, args...)
		if code != 2 || out != "" || !strings.Contains(errs, "version") {
			t.Fatalf("%v: code %d, out %q, errs %q", args, code, out, errs)
		}
	}
}
