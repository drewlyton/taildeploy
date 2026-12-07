package api

import (
	"net/http"

	"github.com/drewlyton/taildeploy/internal/git"
)

// handleRepos answers GET /repos with the configured repo names in config
// order, as an array never null.
func (a *API) handleRepos(w http.ResponseWriter, r *http.Request) {
	names := make([]string, 0, len(a.cfg.Repos))
	for _, repo := range a.cfg.Repos {
		names = append(names, repo.Name)
	}
	writeJSON(w, http.StatusOK, map[string][]string{"repos": names})
}

// handleRefs answers GET /repos/{repo}/refs with the remote branch names of a
// configured repo. An unknown repo is 404; a mirror/fetch failure is 500 with
// the fixed message (the underlying error may name a path and must never
// reach the client).
func (a *API) handleRefs(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("repo")
	crepo, ok := a.cfg.Repo(name)
	if !ok {
		a.serveError(w, errNotFoundf("no repo named %q", name))
		return
	}

	mirror, err := git.EnsureMirror(r.Context(), a.cfg.StateDir, name, crepo.URL)
	if err != nil {
		a.serveError(w, err)
		return
	}
	heads, err := mirror.RemoteHeads(r.Context())
	if err != nil {
		a.serveError(w, err)
		return
	}
	if heads == nil {
		heads = []string{}
	}
	writeJSON(w, http.StatusOK, map[string][]string{"refs": heads})
}
