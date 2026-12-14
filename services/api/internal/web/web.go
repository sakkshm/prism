// Package web serves the embedded operations console. No CDN, no build step:
// the files live in the binary through go:embed.
package web

import (
	"embed"
	"io/fs"
	"net/http"
)

//go:embed all:static
var files embed.FS

// Handler serves static/ at the root of the mux. Assets are never cached:
// the console polls every few seconds and a stale app.js would silently keep
// showing the old behavior after a deploy.
func Handler() http.Handler {
	sub, err := fs.Sub(files, "static")
	if err != nil {
		panic("web: " + err.Error())
	}
	fs := http.FileServer(http.FS(sub))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-cache")
		fs.ServeHTTP(w, r)
	})
}

// JobPage serves the per-job detail page. The page reads the job id from the
// path and fetches /v1/jobs/{id} itself, so there is nothing to template.
func JobPage() http.Handler {
	page, err := files.ReadFile("static/job.html")
	if err != nil {
		panic("web: " + err.Error())
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-cache")
		w.Write(page)
	})
}
