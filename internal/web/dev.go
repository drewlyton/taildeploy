//go:build dev

package web

import (
	"net/http"
	"net/http/httputil"
	"net/url"
	"strings"
)

// devServer is where the Vite dev server listens. Keep in step with
// web/vite.config.ts.
const devServer = "http://127.0.0.1:5173"

// New returns a handler that reverse-proxies UI requests to the Vite dev
// server. The API is served by this binary, not proxied, so a single origin
// works during development the same way it does in production.
//
// Build with: go run -tags dev ./cmd/taildeploy serve
func New() http.Handler {
	target, err := url.Parse(devServer)
	if err != nil {
		panic("web: invalid dev server URL: " + err.Error())
	}

	proxy := httputil.NewSingleHostReverseProxy(target)
	// Server-sent events and any other streaming response must reach the client
	// as it is written, not when the handler returns.
	proxy.FlushInterval = -1

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, APIPrefix) {
			// The API belongs to the daemon. Reaching here means the caller
			// mounted the UI handler above the API handler.
			http.NotFound(w, r)
			return
		}
		proxy.ServeHTTP(w, r)
	})
}
