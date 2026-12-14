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
