package api

import (
	"errors"
	"net/http"

	"github.com/drewlyton/taildeploy/internal/git"
)

// refsJSON is the wire shape of GET /repos/{repo}/refs. Refs is an array never
// null; Default is the remote's default branch, or "" when it has no HEAD
// branch (an empty repository).
type refsJSON struct {
	Refs    []string `json:"refs"`
	Default string   `json:"default"`
}

// handleRepos answers GET /repos with the repo names in repos.json, in file
// order, as an array never null. The wire shape is unchanged; the source is now
// the daemon's own data file rather than the TOML config.
func (a *API) handleRepos(w http.ResponseWriter, r *http.Request) {
	list, err := a.repos.List()
	if err != nil {
		a.serveError(w, err)
		return
	}
	names := make([]string, 0, len(list))
	for _, repo := range list {
		names = append(names, repo.Name)
	}
	writeJSON(w, http.StatusOK, map[string][]string{"repos": names})
}

// handleRefs answers GET /repos/{repo}/refs with the remote branch names of a
// configured repo and the repo's default branch. An unknown repo is 404; a
// remote read failure is 500 with the fixed message (the underlying error may
// name a path and must never reach the client). A remote with no HEAD branch
// (an empty repository) has no default branch: that is an empty string, not an
// error.
//
// Both reads are ls-remote against the URL. A URL-only Remote is enough — and
// is all there is: opening the create form must not fetch the repository.
//
// The default branch is read through the same git.Remote.DefaultBranch the
// creation path uses, so the UI and a create request that omits `branch`
// always agree on what the default is.
func (a *API) handleRefs(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("repo")
	crepo, ok := a.repos.Get(name)
	if !ok {
		a.serveError(w, errNotFoundf("no repo named %q", name))
		return
	}

	remote := git.Remote{URL: crepo.URL}
	heads, err := remote.RemoteHeads(r.Context())
	if err != nil {
		a.serveError(w, err)
		return
	}
	if heads == nil {
		heads = []string{}
	}

	defaultBranch, err := remote.DefaultBranch(r.Context())
	if err != nil {
		// ErrNoRef is the empty-remote case, not a failure. Any other error
		// is a real HEAD read failure and maps to the fixed 500.
		if !errors.Is(err, git.ErrNoRef) {
			a.serveError(w, err)
			return
		}
		defaultBranch = ""
	}

	writeJSON(w, http.StatusOK, refsJSON{Refs: heads, Default: defaultBranch})
}
