// Package web serves the management UI.
//
// The production build embeds the compiled single-page application. A
// development build (-tags dev) instead reverse-proxies to a Vite dev server,
// so the frontend can be edited and hot-reloaded without rebuilding the Go
// binary.
//
// The embed directory always contains a committed placeholder, so this package
// compiles and its tests run on a machine with no Node installed. The frontend
// build is a prerequisite for *shipping*, never for *compiling or testing*.
package web

import (
	"io"
	"mime"
	"net/http"
	"path"
	"strings"
)

// APIPrefix is the path prefix this package must never serve. Requests beneath
// it belong to the API; the SPA fallback below would otherwise swallow them and
// turn a genuine 404 from the API into a page of HTML.
const APIPrefix = "/api/"

// assetsPrefix holds Vite's content-hashed output, which is safe to cache
// forever because a change produces a new filename.
const assetsPrefix = "/assets/"

// indexFile is the shell every client-side route falls back to.
const indexFile = "/index.html"

// placeholderPage is served when the frontend has not been built. It is
// deliberately plain: it means the binary came from a checkout with no frontend
// build, and saying so is more useful than a blank page.
const placeholderPage = `<!doctype html>
<meta charset="utf-8">
<title>taildeploy</title>
<style>
  body { font: 15px/1.5 ui-sans-serif, system-ui, sans-serif; max-width: 40rem;
         margin: 4rem auto; padding: 0 1.5rem; }
  code { font-family: ui-monospace, monospace; background: #f0f0ee;
         padding: .1em .35em; border-radius: 4px; }
  @media (prefers-color-scheme: dark) {
    body { background: #16171a; color: #e9e9e6; }
    code { background: #24262a; }
  }
</style>
<h1>The UI was not built</h1>
<p>This binary was compiled from a checkout where the frontend had not been
built, so only a placeholder is embedded.</p>
<p>Run <code>make web</code> and rebuild, or <code>make dev</code> to work on the
frontend with hot reloading.</p>
<p>The API is unaffected: <code>` + APIPrefix + `</code> is served normally.</p>
`

// handler serves a single-page application from fs.
//
// It deliberately does not use http.FileServer. That redirects any request
// whose path ends in /index.html to "./", which turns the SPA fallback into a
// redirect loop when the fallback itself rewrites the path to /index.html.
// Being explicit here is shorter than working around it and is easier to
// reason about, which matters for the one handler that decides whether a
// deployment's UI loads at all.
func handler(fs http.FileSystem) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, APIPrefix) {
			http.NotFound(w, r)
			return
		}

		name := path.Clean("/" + strings.TrimPrefix(r.URL.Path, "/"))
		if name == "/" {
			name = indexFile
		}

		if serveFrom(w, r, fs, name) {
			return
		}
		// Not a file. Serve the shell so the client-side router can handle the
		// route — which is what makes a deep link survive a reload.
		if serveFrom(w, r, fs, indexFile) {
			return
		}
		writePlaceholder(w)
	})
}

// serveFrom writes the named file if it exists and is not a directory, and
// reports whether it did.
func serveFrom(w http.ResponseWriter, r *http.Request, fs http.FileSystem, name string) bool {
	f, err := fs.Open(name)
	if err != nil {
		return false
	}
	defer f.Close()

	info, err := f.Stat()
	if err != nil || info.IsDir() {
		return false
	}

	if strings.HasPrefix(name, assetsPrefix) {
		w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	} else {
		// The shell, and anything else, must be revalidated: a redeploy
		// changes which hashed asset it references.
		w.Header().Set("Cache-Control", "no-cache")
	}

	if rs, ok := f.(io.ReadSeeker); ok {
		http.ServeContent(w, r, path.Base(name), info.ModTime(), rs)
		return true
	}

	w.Header().Set("Content-Type", contentType(name))
	_, _ = io.Copy(w, f)
	return true
}

func writePlaceholder(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	w.WriteHeader(http.StatusOK)
	_, _ = io.WriteString(w, placeholderPage)
}

func contentType(name string) string {
	if ct := mime.TypeByExtension(path.Ext(name)); ct != "" {
		return ct
	}
	return "application/octet-stream"
}
