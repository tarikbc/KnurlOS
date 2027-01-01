package main

import (
	"compress/gzip"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

func write(t *testing.T, dir string, files map[string]string) string {
	t.Helper()
	for name, text := range files {
		path := filepath.Join(dir, name)
		os.MkdirAll(filepath.Dir(path), 0o755)
		if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func page() map[string]string {
	return map[string]string{
		"index.html":     `<script src="/a/{{v}}/app.js"></script><p>{{t:hello}}</p>`,
		"app.js":         `import './words.js'`,
		"fonts/a.woff2":  "font",
		"fonts/note.txt": "free",
	}
}

const someWords = `{"hello": "Hi <b>", "cli.code": "Code", "welcome.ready": "Ready", "in.title": "Hello, {name}"}`

func made(t *testing.T, files map[string]string, words string) (version, dist string) {
	t.Helper()
	dist = write(t, t.TempDir(), map[string]string{".gitkeep": "", "a/old/app.js": "old", "index.html": "old"})
	version, err := build(write(t, t.TempDir(), files), []byte(words), dist)
	if err != nil {
		t.Fatal(err)
	}
	return version, dist
}

func read(t *testing.T, path ...string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(path...))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestSameFilesSameName(t *testing.T) {
	first, _ := made(t, page(), someWords)
	second, _ := made(t, page(), someWords)
	if first != second || !regexp.MustCompile(`^[0-9a-f]{12}$`).MatchString(first) {
		t.Fatalf("%q and %q", first, second)
	}
}

func TestEachChangeGivesANewName(t *testing.T) {
	first, _ := made(t, page(), someWords)
	for name := range page() {
		files := page()
		files[name] += " "
		if v, _ := made(t, files, someWords); v == first {
			t.Errorf("a change in %s gives the same name", name)
		}
	}
	if v, _ := made(t, page(), strings.Replace(someWords, "Hi", "Ho", 1)); v == first {
		t.Error("a new word gives the same name")
	}
}

func TestWhatIsInTheFolder(t *testing.T) {
	v, dist := made(t, page(), someWords)
	var got []string
	filepath.WalkDir(dist, func(path string, d fs.DirEntry, _ error) error {
		if !d.IsDir() {
			name, _ := filepath.Rel(dist, path)
			got = append(got, strings.Replace(filepath.ToSlash(name), v, "V", 1))
		}
		return nil
	})
	want := []string{".gitkeep", "a/V/app.js", "a/V/app.js.gz", "a/V/fonts/a.woff2", "a/V/fonts/note.txt", "a/V/fonts/note.txt.gz",
		"a/V/words.js", "a/V/words.js.gz", "index.html", "index.html.gz"}
	if slices.Sort(got); !slices.Equal(got, want) {
		t.Fatalf("got  %v\nwant %v", got, want)
	}
	if html := read(t, dist, "index.html"); html != `<script src="/a/`+v+`/app.js"></script><p>Hi &lt;b&gt;</p>` {
		t.Error(html)
	}
	words := read(t, dist, "a", v, "words.js")
	if !strings.HasPrefix(words, "export default {") || !strings.Contains(words, "Hello, {name}") {
		t.Error(words)
	}
	if strings.Contains(words, "cli.") || strings.Contains(words, "welcome.") {
		t.Errorf("words of the command line go to the browser: %s", words)
	}
}

func TestCompressedFilesAreTheSame(t *testing.T) {
	v, dist := made(t, page(), someWords)
	for _, name := range []string{"index.html", "a/" + v + "/app.js", "a/" + v + "/words.js"} {
		f, err := os.Open(filepath.Join(dist, name+".gz"))
		if err != nil {
			t.Fatal(err)
		}
		z, err := gzip.NewReader(f)
		if err != nil {
			t.Fatal(err)
		}
		if b, err := io.ReadAll(z); err != nil || string(b) != read(t, dist, name) {
			t.Errorf("%s: %v", name, err)
		}
		f.Close()
	}
}

func TestUnknownWordStopsTheBuild(t *testing.T) {
	files := page()
	files["index.html"] = "{{t:nothing}}"
	if _, err := build(write(t, t.TempDir(), files), []byte(someWords), t.TempDir()); err == nil || !strings.Contains(err.Error(), "nothing") {
		t.Fatal(err)
	}
}

func TestWorkerKnowsTheFilesOfThisVersion(t *testing.T) {
	files := page()
	files["worker.js"] = "const assets = {{assets}}"
	v, dist := made(t, files, someWords)
	code := read(t, dist, "worker.js")
	for _, name := range []string{"app.js", "words.js", "fonts/a.woff2"} {
		if !strings.Contains(code, "/a/"+v+"/"+name) {
			t.Error(name, code)
		}
	}
	if strings.Contains(code, "worker.js") || strings.Contains(code, "/api/") {
		t.Fatal(code)
	}
}
