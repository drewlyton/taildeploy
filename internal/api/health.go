package api

import "net/http"

// handleHealth answers GET /health with liveness for the daemon itself.
func (a *API) handleHealth(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}
