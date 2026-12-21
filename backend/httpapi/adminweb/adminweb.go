// Package adminweb serves the embedded Flutter Web management application.
package adminweb

import (
	"embed"
	"encoding/json"
	"io/fs"
	"net/http"
)

//go:embed all:dist
var embedded embed.FS

// Handler serves static assets and falls back to index.html for SPA routes.
// adminKey is the startup-pinned server key: it is injected into /env.js so
// same-origin visitors skip the sign-in form (address is implicitly same-origin
// and the key is pinned by MSU_ADMIN_KEY). Anyone able to open the page can
// read the key back, so this is intended for trusted networks.
func Handler(adminKey string) http.Handler {
	dist, err := fs.Sub(embedded, "dist")
	if err != nil {
		panic("adminweb: embedded dist is unavailable: " + err.Error())
	}
	return newHandler(dist, adminKey)
}

func newHandler(dist fs.FS, adminKey string) http.Handler {
	files := http.FileServer(http.FS(spaFileSystem{FS: dist}))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			http.Error(w, http.StatusText(http.StatusMethodNotAllowed), http.StatusMethodNotAllowed)
			return
		}
		if r.URL.Path == "/env.js" && adminKey != "" {
			writeEnvJS(w, adminKey)
			return
		}
		files.ServeHTTP(w, r)
	})
}

func writeEnvJS(w http.ResponseWriter, adminKey string) {
	key, _ := json.Marshal(adminKey)
	w.Header().Set("Content-Type", "application/javascript; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write([]byte(`window.MSP_CONFIG = { serverUrl: "", adminKey: ` + string(key) + ` };`))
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
