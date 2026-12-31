package look

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// server builds a folder from testdata/<name>.txt: small copies of /proc and
// /sys, and what the programs say. A name with "/" at the end is an empty folder.
func server(t *testing.T, name string, change ...string) string {
	t.Helper()
	text, err := os.ReadFile(filepath.Join("testdata", name+".txt"))
	if err != nil {
		t.Fatal(err)
	}
	return unpack(t, strings.NewReplacer(change...).Replace(string(text)))
}

func unpack(t *testing.T, text string) string {
	t.Helper()
	root := t.TempDir()
	for _, file := range strings.Split("\n"+text, "\n-- ")[1:] {
		name, content, ok := strings.Cut(file, " --")
		if !ok {
			t.Fatalf("no end of the name: %q", file)
		}
		if strings.HasSuffix(name, "/") {
			if err := os.MkdirAll(filepath.Join(root, name), 0o755); err != nil {
				t.Fatal(err)
			}
			continue
		}
		put(t, root, name, strings.TrimPrefix(content, "\n")+"\n")
	}
	return root
}

func put(t *testing.T, root, name, content string) {
	t.Helper()
	path := filepath.Join(root, name)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// programs puts small programs before the real ones. Each one is a shell script.
// $0 is in its own folder, so a script can read and write files there.
func programs(t *testing.T, scripts map[string]string) (dir string) {
	t.Helper()
	dir = t.TempDir()
	for name, script := range scripts {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/sh\ncd \"$(dirname \"$0\")\"\n"+script+"\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", dir+":/usr/bin:/bin")
	return dir
}

func recorded(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// lines gives how often a program ran, if it writes one line each time.
func lines(t *testing.T, path string) []string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	return strings.Split(strings.TrimSuffix(string(b), "\n"), "\n")
}
