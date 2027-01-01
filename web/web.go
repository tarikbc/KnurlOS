// Package web holds the screens and serves them.
package web

import (
	"bytes"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"io/fs"
	"mime"
	"net/http"
	"path"
	"strings"
	"time"
)

//go:embed all:dist
var dist embed.FS

// Files are the screens that "make web" put into the program.
func Files() fs.FS {
	files, err := fs.Sub(dist, "dist")
	if err != nil {
		panic(err)
	}
	return files
}

// A small Debian has no list of file types, so this is our own.
var types = map[string]string{
	".html":        "text/html; charset=utf-8",
	".js":          "text/javascript; charset=utf-8",
	".css":         "text/css; charset=utf-8",
	".png":         "image/png",
	".webmanifest": "application/manifest+json",
	".svg":         "image/svg+xml",
	".txt":         "text/plain; charset=utf-8",
	".woff2":       "font/woff2",
}

const (
	// Only our own files run. This also stops a script that somebody puts into a name.
	security = "default-src 'none'; script-src 'self'; style-src 'self'; font-src 'self'; img-src 'self' data:; " +
		ownAddress + "; manifest-src 'self'; worker-src 'self'; base-uri 'none'; form-action 'self'; frame-ancestors 'none'"
	ownAddress = "connect-src 'self'"
	forever    = "public, max-age=31536000, immutable" // each version has its own folder

	// loadAgain is for a page that a browser kept from before an update. The time
	// stops a circle.
	loadAgain = "if (Date.now() - (sessionStorage.again || 0) > 10000) { sessionStorage.again = Date.now(); location.reload() }\n"
)

type file struct {
	kind, tag   string
	data, small []byte
}

// Handler serves the screens. It reads them one time and keeps them in memory.
// also gives the other addresses that the page may ask. It can be nil.
func Handler(files fs.FS, also func(*http.Request) []string) http.Handler {
	all := map[string]file{}
	fs.WalkDir(files, ".", func(name string, d fs.DirEntry, err error) error {
		kind := types[path.Ext(name)]
		if err != nil || d.IsDir() || kind == "" {
			return nil
		}
		f := file{kind: kind}
		if f.data, err = fs.ReadFile(files, name); err != nil {
			return nil
		}
		f.small, _ = fs.ReadFile(files, name+".gz")
		sum := sha256.Sum256(f.data)
		f.tag = hex.EncodeToString(sum[:8])
		all["/"+name] = f
		return nil
	})
	if page, ok := all["/index.html"]; ok {
		all["/"] = page
		delete(all, "/index.html")
	}

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", security)
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			h.Set("Allow", "GET, HEAD")
			http.Error(w, "only GET", http.StatusMethodNotAllowed)
			return
		}
		f, ok := all[r.URL.Path]
		switch {
		case ok:
		case r.URL.Path == "/":
			http.Error(w, "The screens are not in this program. Run make web, then build it again.", http.StatusServiceUnavailable)
			return
		case strings.HasPrefix(r.URL.Path, "/a/") && path.Base(r.URL.Path) == "app.js":
			h.Set("Cache-Control", "no-store")
			h.Set("Content-Type", types[".js"])
			w.Write([]byte(loadAgain))
			return
		default:
			http.NotFound(w, r)
			return
		}
		if r.URL.Path == "/worker.js" {
			h.Set("Cache-Control", "no-cache")
		} else if r.URL.Path != "/" {
			h.Set("Cache-Control", forever)
		} else {
			h.Set("Cache-Control", "no-cache")
			if also != nil {
				h.Set("Content-Security-Policy", strings.Replace(security, ownAddress, strings.Join(append([]string{ownAddress}, also(r)...), " "), 1))
			}
		}
		h.Set("Content-Type", f.kind)
		data := f.data
		if f.small != nil {
			h.Set("Vary", "Accept-Encoding")
			if takesGzip(r) {
				h.Set("Content-Encoding", "gzip")
				data, f.tag = f.small, f.tag+"-gz"
			}
		}
		h.Set("ETag", `"`+f.tag+`"`)
		http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(data))
	})
}

func takesGzip(r *http.Request) bool {
	for part := range strings.SplitSeq(r.Header.Get("Accept-Encoding"), ",") {
		kind, values, err := mime.ParseMediaType(strings.TrimSpace(part))
		if err == nil && kind == "gzip" {
			return strings.Trim(values["q"], "0.") != "" || values["q"] == ""
		}
	}
	return false
}
