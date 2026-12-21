// Package adminweb serves the embedded Flutter Web management application.
package adminweb

import (
	"embed"
	"io/fs"
	"net/http"
)

//go:embed all:dist
var embedded embed.FS

// Handler serves static assets and falls back to index.html for SPA routes.
func Handler() http.Handler {
	dist, err := fs.Sub(embedded, "dist")
	if err != nil {
		panic("adminweb: embedded dist is unavailable: " + err.Error())
	}
	return newHandler(dist)
}

func newHandler(dist fs.FS) http.Handler {
	files := http.FileServer(http.FS(spaFileSystem{FS: dist}))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			http.Error(w, http.StatusText(http.StatusMethodNotAllowed), http.StatusMethodNotAllowed)
			return
		}
		files.ServeHTTP(w, r)
	})
}

type spaFileSystem struct {
	fs.FS
}

func (f spaFileSystem) Open(name string) (fs.File, error) {
	file, err := f.FS.Open(name)
	if err == nil {
		return file, nil
	}
	index, indexErr := f.FS.Open("index.html")
	if indexErr != nil {
		return nil, err
	}
	return index, nil
}
