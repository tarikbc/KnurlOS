// Command webbuild makes web/dist from web/src and the words. All files of one
// version are in one folder with a name that comes from their contents. So a
// browser can keep them forever, and they load each other by their normal names.
package main

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"html"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/tarikbc/KnurlOS/words"
)

func main() {
	src := flag.String("src", "web/src", "the folder with the screens")
	dist := flag.String("dist", "web/dist", "the folder to make")
	flag.Parse()
	version, err := build(*src, words.JSON, *dist)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	fmt.Println(version)
}

// notForTheBrowser are the words that only the command line shows.
var notForTheBrowser = []string{"cli.", "welcome."}

// small are the files that get smaller. The typeface is compressed already.
var small = []string{".html", ".js", ".css", ".svg", ".txt", ".webmanifest"}

func build(src string, texts []byte, dist string) (version string, err error) {
	var all map[string]string
	if err := json.Unmarshal(texts, &all); err != nil {
		return "", err
	}
	script, err := wordsScript(all)
	if err != nil {
		return "", err
	}
	files := map[string][]byte{"words.js": script}
	err = filepath.WalkDir(src, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || strings.HasPrefix(d.Name(), ".") {
			return err
		}
		name, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		files[filepath.ToSlash(name)], err = os.ReadFile(path)
		return err
	})
	if err != nil {
		return "", err
	}

	sum := sha256.New()
	names := make([]string, 0, len(files))
	for name := range files {
		names = append(names, name)
	}
	slices.Sort(names)
	for _, name := range names {
		fmt.Fprintf(sum, "%s %d\n", name, len(files[name]))
		sum.Write(files[name])
	}
	version = hex.EncodeToString(sum.Sum(nil))[:12]

	page, err := fill(files["index.html"], version, all)
	if err != nil {
		return "", err
	}
	delete(files, "index.html")
	if worker, ok := files["worker.js"]; ok {
		delete(files, "worker.js")
		var assets []string
		for _, name := range names {
			if _, ok := files[name]; ok {
				assets = append(assets, "/a/"+version+"/"+name)
			}
		}
		encoded, err := json.Marshal(assets)
		if err != nil {
			return "", err
		}
		worker = bytes.ReplaceAll(worker, []byte("{{assets}}"), encoded)
		if err := put(filepath.Join(dist, "worker.js"), worker); err != nil {
			return "", err
		}
	}
	if err := os.RemoveAll(filepath.Join(dist, "a")); err != nil {
		return "", err
	}
	for name, data := range files {
		if err := put(filepath.Join(dist, "a", version, filepath.FromSlash(name)), data); err != nil {
			return "", err
		}
	}
	return version, put(filepath.Join(dist, "index.html"), page)
}

func wordsScript(all map[string]string) ([]byte, error) {
	some := map[string]string{}
	for key, text := range all {
		if !slices.ContainsFunc(notForTheBrowser, func(p string) bool { return strings.HasPrefix(key, p) }) {
			some[key] = text
		}
	}
	b, err := json.Marshal(some) // in the order of the keys
	return []byte("export default " + string(b) + ";\n"), err
}

var place = regexp.MustCompile(`\{\{(v|t:[^}]+)\}\}`)

// fill puts the version and the words into the page.
func fill(page []byte, version string, all map[string]string) (filled []byte, err error) {
	filled = place.ReplaceAllFunc(page, func(m []byte) []byte {
		name := string(m[2 : len(m)-2])
		if name == "v" {
			return []byte(version)
		}
		text, ok := all[name[2:]]
		if !ok {
			err = fmt.Errorf("index.html: there is no text %q", name[2:])
		}
		return []byte(html.EscapeString(text))
	})
	return filled, err
}

func put(path string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	if slices.Contains(small, filepath.Ext(path)) {
		var b bytes.Buffer
		z, err := gzip.NewWriterLevel(&b, gzip.BestCompression)
		if err != nil {
			return err
		}
		if _, err := z.Write(data); err != nil {
			return err
		}
		if err := z.Close(); err != nil {
			return err
		}
		if err := os.WriteFile(path+".gz", b.Bytes(), 0o644); err != nil {
			return err
		}
	}
	return os.WriteFile(path, data, 0o644)
}
