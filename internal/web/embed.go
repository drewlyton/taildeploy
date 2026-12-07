//go:build !dev

package web

import (
	"embed"
	"io/fs"
	"net/http"
)

// dist holds the compiled single-page application. The directory always exists
// because a placeholder is committed, so this compiles on a checkout where the
// frontend has never been built.
//
//go:embed all:dist
var dist embed.FS

// New returns a handler serving the embedded management UI.
func New() http.Handler {
	sub, err := fs.Sub(dist, "dist")
	if err != nil {
		// The embed directive above guarantees the directory exists.
		panic("web: embedded dist directory is missing: " + err.Error())
	}
	return handler(http.FS(sub))
}
