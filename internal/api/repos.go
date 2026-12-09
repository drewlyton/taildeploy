package api

import (
	"encoding/json"
	"errors"
	"net/http"

	"github.com/drewlyton/tailsite/internal/deploy"
	"github.com/drewlyton/tailsite/internal/git"
	"github.com/drewlyton/tailsite/internal/repos"
	"github.com/drewlyton/tailsite/internal/spec"
)

// repoJSON is a repos.Repo re-presented for the wire. It is deliberately its
// own type rather than the on-disk one, so a change to repos.json's shape does
// not silently change the API. build and run are omitted when the repo declares
// no override, so a client can tell "no override" from "an override with an
// empty command"; inside a run block, ports is always present (a repo that does
// not set it carries 0, which means "inherit the default").
type repoJSON struct {
	Name  string      `json:"name"`
	URL   string      `json:"url"`
	Build *spec.Build `json:"build,omitempty"`
	Run   *spec.Run   `json:"run,omitempty"`
}

// presentRepo maps a stored entry to its wire form.
func presentRepo(r repos.Repo) repoJSON {
	return repoJSON{Name: r.Name, URL: r.URL, Build: r.Build, Run: r.Run}
}

// repoRequest is the body of a repo write. name is required for POST and must
// be absent or equal to the path on PUT. build and run are the repo's optional
// overrides; omitting one clears it, so the write is a replacement, not a
// merge.
type repoRequest struct {
	Name  string      `json:"name"`
	URL   string      `json:"url"`
	Build *spec.Build `json:"build"`
	Run   *spec.Run   `json:"run"`
}

// mapRepoError turns the repos and deploy sentinels a repo write can return
// into the API's typed errors: an unstorable entry and an unrunnable override
// are both a 422, a duplicate name is a 409, and a missing name is a 404.
// Anything unrecognized is left for classify (a 500, logged not shipped).
func mapRepoError(err error) error {
	switch {
	case errors.Is(err, repos.ErrInvalid),
		errors.Is(err, deploy.ErrRelativeCommand),
		errors.Is(err, deploy.ErrInvalidEnv):
		return errInvalidf("%v", err)
	case errors.Is(err, repos.ErrExists):
		return errConflictf("%v", err)
	case errors.Is(err, repos.ErrNotFound):
		return errNotFoundf("%v", err)
	default:
		return err
	}
}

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

// handleGetRepo answers GET /repos/{repo} with one entry, including its build
// and run overrides. The create form needs only the names from GET /repos, but
// the management screen needs the whole entry to edit it. An unknown name is
// 404.
func (a *API) handleGetRepo(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("repo")
	repo, ok := a.repos.Get(name)
	if !ok {
		a.serveError(w, errNotFoundf("no repo named %q", name))
		return
	}
	writeJSON(w, http.StatusOK, presentRepo(repo))
}

// handleCreateRepo answers POST /repos, adding an entry to repos.json. It is
// synchronous: the store write is atomic under the same lock the CLI uses, so
// a running daemon's next create sees it. A duplicate name is a 409 and an
// entry that could not be stored or run is a 422. The URL is not fetched — a
// write must not depend on the remote being reachable — so an entry is accepted
// on its shape, and an unreachable remote fails later at refs or create.
func (a *API) handleCreateRepo(w http.ResponseWriter, r *http.Request) {
	var req repoRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		a.serveError(w, errBadRequestf("malformed JSON body"))
		return
	}

	repo := repos.Repo{Name: req.Name, URL: req.URL, Build: req.Build, Run: req.Run}
	if err := repo.Validate(); err != nil {
		a.serveError(w, mapRepoError(err))
		return
	}
	if err := deploy.ValidateRunOverrides(repo.Run); err != nil {
		a.serveError(w, mapRepoError(err))
		return
	}
	if err := a.repos.Add(repo); err != nil {
		a.serveError(w, mapRepoError(err))
		return
	}

	writeJSON(w, http.StatusCreated, presentRepo(repo))
	a.logCaller(r, "repo add", repo.Name)
}

// handleUpdateRepo answers PUT /repos/{repo}, replacing the entry in place. It
// is a full replacement: an omitted build or run clears that override. A name
// in the body must match the path, so a client cannot rename through a write
// meant to edit. An unknown name is 404, a duplicate cannot arise (the path
// names the entry), and an invalid entry is a 422.
func (a *API) handleUpdateRepo(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("repo")

	var req repoRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		a.serveError(w, errBadRequestf("malformed JSON body"))
		return
	}
	if req.Name != "" && req.Name != name {
		a.serveError(w, errInvalidf("name in the body (%q) does not match the path (%q)", req.Name, name))
		return
	}

	repo := repos.Repo{Name: name, URL: req.URL, Build: req.Build, Run: req.Run}
	if err := repo.Validate(); err != nil {
		a.serveError(w, mapRepoError(err))
		return
	}
	if err := deploy.ValidateRunOverrides(repo.Run); err != nil {
		a.serveError(w, mapRepoError(err))
		return
	}
	if err := a.repos.Update(repo); err != nil {
		a.serveError(w, mapRepoError(err))
		return
	}

	writeJSON(w, http.StatusOK, presentRepo(repo))
	a.logCaller(r, "repo update", name)
}

// handleDeleteRepo answers DELETE /repos/{repo}, removing the entry and
// answering 204 with no body. It does not consult deployments: an entry has no
// ownership of the deployments made from it. Every deployment record carries
// the repo URL it was created with, so a live deployment keeps being polled and
// redeployed after its repo is removed; only re-driving a record that predates
// the repo URL would need the entry, and that is recorded stopped. An unknown
// name is 404, matching DELETE /deployments/{name}.
func (a *API) handleDeleteRepo(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("repo")
	if err := a.repos.Remove(name); err != nil {
		a.serveError(w, mapRepoError(err))
		return
	}
	a.logCaller(r, "repo remove", name)
	w.WriteHeader(http.StatusNoContent)
}
