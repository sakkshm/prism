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

// Handler serves static/ at the root of the mux.
func Handler() http.Handler {
	sub, err := fs.Sub(files, "static")
	if err != nil {
		panic("web: " + err.Error())
	}
	return http.FileServer(http.FS(sub))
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
		w.Write(page)
	})
}
