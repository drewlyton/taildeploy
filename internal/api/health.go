package api

import (
	"net/http"
	"strconv"

	"github.com/drewlyton/taildeploy/internal/fsutil"
)

// handleHealth answers GET /health with liveness for the daemon itself, plus
// the free space on the state filesystem so a monitor can see a disk filling
// before builds start failing on it. A filesystem whose free space cannot be
// measured simply omits the field; health is still ok.
func (a *API) handleHealth(w http.ResponseWriter, r *http.Request) {
	resp := map[string]string{"status": "ok"}
	if free, err := fsutil.FreeBytes(a.cfg.StateDir); err == nil {
		resp["disk_free_bytes"] = strconv.FormatInt(free, 10)
	}
	writeJSON(w, http.StatusOK, resp)
}
