package web

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/tarikbc/KnurlOS/internal/judge"
	"github.com/tarikbc/KnurlOS/words"
)

func packed(text string) []byte {
	var b bytes.Buffer
	z := gzip.NewWriter(&b)
	io.WriteString(z, text)
	z.Close()
	return b.Bytes()
}

func site() fstest.MapFS {
	return fstest.MapFS{
		".gitkeep":                 {},
		"index.html":               {Data: []byte("page")},
		"index.html.gz":            {Data: packed("page")},
		"a/0123456789ab/app.js":    {Data: []byte("script")},
		"a/0123456789ab/app.js.gz": {Data: packed("script")},
		"a/0123456789ab/f/x.woff2": {Data: []byte("font")},
	}
}

func ask(h http.Handler, method, path string, headers ...string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, "https://nas.local"+path, nil)
	for _, line := range headers {
		k, v, _ := strings.Cut(line, ": ")
		r.Header.Set(k, v)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func TestCacheHeaders(t *testing.T) {
	h := Handler(site(), nil)
	for path, want := range map[string][3]string{
		"/":                         {"page", "no-cache", "text/html; charset=utf-8"},
		"/a/0123456789ab/app.js":    {"script", "public, max-age=31536000, immutable", "text/javascript; charset=utf-8"},
		"/a/0123456789ab/f/x.woff2": {"font", "public, max-age=31536000, immutable", "font/woff2"},
	} {
		w := ask(h, "GET", path)
		got := [3]string{w.Body.String(), w.Header().Get("Cache-Control"), w.Header().Get("Content-Type")}
		if w.Code != 200 || got != want {
			t.Errorf("%s: %d %q", path, w.Code, got)
		}
	}
}

func TestCompressedOnlyIfTheBrowserTakesIt(t *testing.T) {
	h := Handler(site(), nil)
	for _, path := range []string{"/", "/a/0123456789ab/app.js"} {
		plain, small := ask(h, "GET", path), ask(h, "GET", path, "Accept-Encoding: br, gzip")
		if plain.Header().Get("Content-Encoding") != "" || small.Header().Get("Content-Encoding") != "gzip" {
			t.Errorf("%s: %v and %v", path, plain.Header(), small.Header())
		}
		z, err := gzip.NewReader(small.Body)
		if err != nil {
			t.Fatal(err)
		}
		if b, _ := io.ReadAll(z); string(b) != plain.Body.String() {
			t.Errorf("%s: %q and %q", path, b, plain.Body)
		}
		if plain.Header().Get("Vary") != "Accept-Encoding" || small.Header().Get("Vary") != "Accept-Encoding" {
			t.Errorf("%s: no Vary", path)
		}
		if refused := ask(h, "GET", path, "Accept-Encoding: gzip;q=0"); refused.Header().Get("Content-Encoding") != "" {
			t.Errorf("%s: gzip for a browser that refuses it", path)
		}
	}
	if w := ask(h, "GET", "/a/0123456789ab/f/x.woff2", "Accept-Encoding: gzip"); w.Header().Get("Content-Encoding") != "" || w.Body.String() != "font" {
		t.Errorf("the font: %v", w.Header())
	}
}

func TestUnchangedPageIsNotSentAgain(t *testing.T) {
	h := Handler(site(), nil)
	tag := ask(h, "GET", "/").Header().Get("ETag")
	if w := ask(h, "GET", "/", "If-None-Match: "+tag); tag == "" || w.Code != 304 || w.Body.Len() != 0 {
		t.Fatalf("%q: %d", tag, w.Code)
	}
	if small := ask(h, "GET", "/", "Accept-Encoding: gzip").Header().Get("ETag"); small == tag {
		t.Fatal("two different answers have the same tag")
	}
}

func TestOtherPaths(t *testing.T) {
	h := Handler(site(), nil)
	for _, path := range []string{"/x", "/a/", "/a/0123456789ab/", "/.gitkeep", "/index.html.gz", "/a/0123456789ab/app.js.gz", "/a/0123456789ab/none.js", "/a/../index.html"} {
		if w := ask(h, "GET", path); w.Code != 404 {
			t.Errorf("%s: %d %q", path, w.Code, w.Body)
		}
	}
	if w := ask(h, "POST", "/"); w.Code != 405 {
		t.Errorf("POST: %d", w.Code)
	}
	if w := ask(h, "HEAD", "/"); w.Code != 200 || w.Body.Len() != 0 {
		t.Errorf("HEAD: %d", w.Code)
	}
}

// A page that a browser kept from before an update asks for a folder that is gone.
func TestOldVersionLoadsThePageAgain(t *testing.T) {
	w := ask(Handler(site(), nil), "GET", "/a/ba9876543210/app.js")
	if w.Code != 200 || !strings.Contains(w.Body.String(), "location.reload()") || w.Header().Get("Cache-Control") != "no-store" ||
		w.Header().Get("Content-Type") != "text/javascript; charset=utf-8" {
		t.Fatalf("%d %v %s", w.Code, w.Header(), w.Body)
	}
}

func TestSecurityHeaders(t *testing.T) {
	w := ask(Handler(site(), nil), "GET", "/")
	want := "default-src 'none'; script-src 'self'; style-src 'self'; font-src 'self'; img-src 'self' data:; connect-src 'self'; manifest-src 'self'; worker-src 'self'; base-uri 'none'; form-action 'self'; frame-ancestors 'none'"
	if got := w.Header().Get("Content-Security-Policy"); got != want {
		t.Errorf("%q", got)
	}
	if w.Header().Get("X-Content-Type-Options") != "nosniff" || w.Header().Get("Referrer-Policy") != "no-referrer" {
		t.Errorf("%v", w.Header())
	}
}

// The page may ask other addresses only if the panel says so, and no script may.
func TestOtherAddresses(t *testing.T) {
	also := []string{"https://nas.example.net:8443"}
	h := Handler(site(), func(*http.Request) []string { return also })
	got := ask(h, "GET", "/").Header().Get("Content-Security-Policy")
	if want := strings.Replace(security, "connect-src 'self'", "connect-src 'self' https://nas.example.net:8443", 1); got != want || want == security {
		t.Errorf("%q", got)
	}
	if got := ask(h, "GET", "/a/0123456789ab/app.js").Header().Get("Content-Security-Policy"); got != security {
		t.Errorf("a script: %q", got)
	}
	// A browser that has this page already must get the new header with it.
	tag := ask(h, "GET", "/").Header().Get("ETag")
	if w := ask(h, "GET", "/", "If-None-Match: "+tag); w.Code != 304 || w.Header().Get("Content-Security-Policy") != got {
		t.Errorf("%d %v", w.Code, w.Header())
	}
	also = nil
	if got := ask(h, "GET", "/").Header().Get("Content-Security-Policy"); got != security {
		t.Errorf("no other address: %q", got)
	}
}

func TestWithoutTheScreens(t *testing.T) {
	w := ask(Handler(fstest.MapFS{".gitkeep": {}}, nil), "GET", "/")
	if w.Code != 503 || !strings.Contains(w.Body.String(), "make web") {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
}

// The first page with everything that it loads.
func TestFirstPageIsSmall(t *testing.T) {
	if _, err := fs.Stat(Files(), "index.html"); err != nil {
		t.Skip("make web did not run")
	}
	sum := 0
	fs.WalkDir(Files(), ".", func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		if _, err := fs.Stat(Files(), path+".gz"); err != nil && !strings.HasSuffix(path, ".txt.gz") {
			i, _ := d.Info()
			sum += int(i.Size())
		}
		return nil
	})
	if t.Logf("%d bytes", sum); sum == 0 || sum > 200*1000 {
		t.Fatalf("%d bytes", sum)
	}
}

// Each text is used, and each text that we use exists.
func TestWords(t *testing.T) {
	var all map[string]string
	if err := json.Unmarshal(words.JSON, &all); err != nil {
		t.Fatal(err)
	}
	used := map[string]bool{}
	use := func(path, key string) {
		used[key], used[key+".one"] = true, true // one thing can have its own words
		if _, ok := all[key]; !ok {
			t.Errorf("%s: %q is not in words/en.json", path, key)
		}
	}
	changes := regexp.MustCompile(`\$\{[^}]*\}`)
	look := func(dir, ext string, form *regexp.Regexp) {
		filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || filepath.Ext(path) != ext || strings.HasSuffix(path, "_test.go") {
				return err
			}
			b, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			for _, m := range form.FindAllStringSubmatch(string(b), -1) {
				if !strings.Contains(m[1], "${") {
					use(path, m[1])
					continue
				}
				// t(`app.${state}.short`) uses all texts of this form.
				parts := changes.Split(m[1], -1)
				for i := range parts {
					parts[i] = regexp.QuoteMeta(parts[i])
				}
				form, some := regexp.MustCompile("^"+strings.Join(parts, `[^.]+`)+"$"), false
				for key := range all {
					if form.MatchString(key) {
						use(path, key)
						some = true
					}
				}
				if !some {
					t.Errorf("%s: no text is like %s", path, m[1])
				}
			}
			return nil
		})
	}
	look("src", ".js", regexp.MustCompile(`\bt\('([^']+)'`))
	look("src", ".js", regexp.MustCompile("\\bt\\(`([^$`][^`]*)`"))
	look("src", ".html", regexp.MustCompile(`\{\{t:([^}]+)\}\}`))
	look("../cmd", ".go", regexp.MustCompile(`words\.T\("([^"]+)"`))
	look("../internal", ".go", regexp.MustCompile(`words\.T\("([^"]+)"`))
	// A finding of the judge names its texts by its key.
	finding := regexp.MustCompile(`^(` + strings.ReplaceAll(strings.Join(judge.Keys, "|"), ".", `\.`) + `)\.(title|text|all|do|short|safe|lost|before|other|more|unknown|rest|free)(\.one)?$|^what\.`)
	for key := range all {
		if !used[key] && !finding.MatchString(key) {
			t.Errorf("nobody uses %q", key)
		}
	}
}

// The page asks for all its files at once. A file that is not in this list comes
// only after another one, and that costs time on a slow network.
func TestPageAsksForAllScripts(t *testing.T) {
	page, err := os.ReadFile("src/index.html")
	if err != nil {
		t.Fatal(err)
	}
	scripts, err := filepath.Glob("src/*.js")
	if err != nil || len(scripts) == 0 {
		t.Fatal(scripts, err)
	}
	for _, path := range append(scripts, "src/words.js") {
		if name := filepath.Base(path); name != "app.js" && name != "worker.js" && !strings.Contains(string(page), `<link rel="modulepreload" href="/a/{{v}}/`+name+`">`) {
			t.Errorf("index.html does not ask for %s", name)
		}
	}
	for _, m := range regexp.MustCompile(`modulepreload" href="/a/\{\{v\}\}/([^"]+)"`).FindAllStringSubmatch(string(page), -1) {
		if _, err := os.Stat("src/" + m[1]); err != nil && m[1] != "words.js" {
			t.Errorf("index.html asks for %s, and there is none", m[1])
		}
	}
}
