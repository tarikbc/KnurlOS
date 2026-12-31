// Package web holds the screens and serves them.
package web

import (
	"embed"
	"io/fs"
	"net/http"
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

// Handler serves the screens.
func Handler(files fs.FS) http.Handler { return http.FileServerFS(files) }
