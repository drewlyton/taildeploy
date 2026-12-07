package api

import "net/http"

// handleMe answers GET /me with the caller's identity. The identity headers are
// only read when cfg.Identity is true: when it is false the node was not asked
// to inject (and therefore not asked to strip client-supplied) copies, so
// reading them would let any peer forge a login.
func (a *API) handleMe(w http.ResponseWriter, r *http.Request) {
	login, name := "", ""
	authenticated := false
	if a.cfg.Identity {
		login = r.Header.Get("Tailscale-User-Login")
		name = r.Header.Get("Tailscale-User-Name")
		authenticated = login != ""
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"login":         login,
		"name":          name,
		"authenticated": authenticated,
	})
}
