package api

import (
	"encoding/json"
	"errors"
	"net/http"

	"github.com/drewlyton/taildeploy/internal/deploy"
	"github.com/drewlyton/taildeploy/internal/git"
	"github.com/drewlyton/taildeploy/internal/projects"
	"github.com/drewlyton/taildeploy/internal/spec"
)

// projectJSON is a projects.Project re-presented for the wire. It is deliberately its
// own type rather than the on-disk one, so a change to projects.json's shape does
// not silently change the API. build and run are omitted when the project declares
// no override, so a client can tell "no override" from "an override with an
// empty command"; inside a run block, ports is always present (a project that does
// not set it carries 0, which means "inherit the default").
type projectJSON struct {
	Name  string      `json:"name"`
	URL   string      `json:"url"`
	Build *spec.Build `json:"build,omitempty"`
	Run   *spec.Run   `json:"run,omitempty"`

	Ephemeral *bool `json:"ephemeral,omitempty"`
	Temporary *bool `json:"temporary,omitempty"`
	TTLDays   int   `json:"ttl_days,omitempty"`
}

// presentProject maps a stored entry to its wire form.
func presentProject(r projects.Project) projectJSON {
	return projectJSON{
		Name:      r.Name,
		URL:       r.URL,
		Build:     r.Build,
		Run:       r.Run,
		Ephemeral: r.Ephemeral,
		Temporary: r.Temporary,
		TTLDays:   r.TTLDays,
	}
}

// projectRequest is the body of a project write. name is required for POST and must
// be absent or equal to the path on PUT. build and run are the project's optional
// overrides; omitting one clears it, so the write is a replacement, not a
// merge. ephemeral, temporary, and ttl_days are the lifecycle defaults; omitting
// a pointer clears it back to the constant.
type projectRequest struct {
	Name  string      `json:"name"`
	URL   string      `json:"url"`
	Build *spec.Build `json:"build"`
	Run   *spec.Run   `json:"run"`

	Ephemeral *bool `json:"ephemeral"`
	Temporary *bool `json:"temporary"`
	TTLDays   int   `json:"ttl_days"`
}

// projectFromRequest maps a write body to an entry. name is the identity: the
// body's on POST, the path's on PUT.
func projectFromRequest(name string, req projectRequest) projects.Project {
	return projects.Project{
		Name:      name,
		URL:       req.URL,
		Build:     req.Build,
		Run:       req.Run,
		Ephemeral: req.Ephemeral,
		Temporary: req.Temporary,
		TTLDays:   req.TTLDays,
	}
}

// mapProjectError turns the projects and deploy sentinels a project write can return
// into the API's typed errors: an unstorable entry and a run script that is
// missing or unrunnable are all a 422, a duplicate name is a 409, and a missing
// name is a 404. Anything unrecognized is left for classify (a 500, logged not
// shipped).
func mapProjectError(err error) error {
	switch {
	case errors.Is(err, projects.ErrInvalid),
		errors.Is(err, deploy.ErrNoCommand),
		errors.Is(err, deploy.ErrRelativeCommand),
		errors.Is(err, deploy.ErrInvalidEnv):
		return errInvalidf("%v", err)
	case errors.Is(err, projects.ErrExists):
		return errConflictf("%v", err)
	case errors.Is(err, projects.ErrNotFound):
		return errNotFoundf("%v", err)
	default:
		return err
	}
}

// refsJSON is the wire shape of GET /projects/{project}/refs. Refs is an array never
// null; Default is the remote's default branch, or "" when it has no HEAD
// branch (an empty repository).
type refsJSON struct {
	Refs    []string `json:"refs"`
	Default string   `json:"default"`
}

// handleProjects answers GET /projects with the project names in projects.json, in file
// order, as an array never null. The wire shape is unchanged; the source is now
// the daemon's own data file rather than the TOML config.
func (a *API) handleProjects(w http.ResponseWriter, r *http.Request) {
	list, err := a.projects.List()
	if err != nil {
		a.serveError(w, err)
		return
	}
	names := make([]string, 0, len(list))
	for _, project := range list {
		names = append(names, project.Name)
	}
	writeJSON(w, http.StatusOK, map[string][]string{"projects": names})
}

// handleRefs answers GET /projects/{project}/refs with the remote branch names of a
// configured project and the project's default branch. An unknown project is 404; a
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
	name := r.PathValue("project")
	proj, ok := a.projects.Get(name)
	if !ok {
		a.serveError(w, errNotFoundf("no project named %q", name))
		return
	}

	remote := git.Remote{URL: proj.URL}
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

// handleGetProject answers GET /projects/{project} with one entry, including its build
// and run overrides. The create form needs only the names from GET /projects, but
// the management screen needs the whole entry to edit it. An unknown name is
// 404.
func (a *API) handleGetProject(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("project")
	project, ok := a.projects.Get(name)
	if !ok {
		a.serveError(w, errNotFoundf("no project named %q", name))
		return
	}
	writeJSON(w, http.StatusOK, presentProject(project))
}

// handleCreateProject answers POST /projects, adding an entry to projects.json. It is
// synchronous: the store write is atomic under the same lock the CLI uses, so
// a running daemon's next create sees it. A duplicate name is a 409 and an
// entry that could not be stored or run is a 422. The URL is not fetched — a
// write must not depend on the remote being reachable — so an entry is accepted
// on its shape, and an unreachable remote fails later at refs or create.
func (a *API) handleCreateProject(w http.ResponseWriter, r *http.Request) {
	var req projectRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		a.serveError(w, errBadRequestf("malformed JSON body"))
		return
	}

	project := projectFromRequest(req.Name, req)
	if err := project.Validate(); err != nil {
		a.serveError(w, mapProjectError(err))
		return
	}
	if err := deploy.ValidateRun(project.Run); err != nil {
		a.serveError(w, mapProjectError(err))
		return
	}
	if err := a.projects.Add(project); err != nil {
		a.serveError(w, mapProjectError(err))
		return
	}

	writeJSON(w, http.StatusCreated, presentProject(project))
	a.logCaller(r, "project add", project.Name)
}

// handleUpdateProject answers PUT /projects/{project}, replacing the entry in place. It
// is a full replacement: an omitted build or run clears that override. A name
// in the body must match the path, so a client cannot rename through a write
// meant to edit. An unknown name is 404, a duplicate cannot arise (the path
// names the entry), and an invalid entry is a 422.
func (a *API) handleUpdateProject(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("project")

	var req projectRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		a.serveError(w, errBadRequestf("malformed JSON body"))
		return
	}
	if req.Name != "" && req.Name != name {
		a.serveError(w, errInvalidf("name in the body (%q) does not match the path (%q)", req.Name, name))
		return
	}

	project := projectFromRequest(name, req)
	if err := project.Validate(); err != nil {
		a.serveError(w, mapProjectError(err))
		return
	}
	if err := deploy.ValidateRun(project.Run); err != nil {
		a.serveError(w, mapProjectError(err))
		return
	}
	if err := a.projects.Update(project); err != nil {
		a.serveError(w, mapProjectError(err))
		return
	}

	writeJSON(w, http.StatusOK, presentProject(project))
	a.logCaller(r, "project update", name)
}

// handleDeleteProject answers DELETE /projects/{project}, removing the entry and
// answering 204 with no body. It does not consult deployments: an entry has no
// ownership of the deployments made from it. Every deployment record carries
// the project URL it was created with, so a live deployment keeps being polled and
// redeployed after its project is removed; only re-driving a record that predates
// the project URL would need the entry, and that is recorded stopped. An unknown
// name is 404, matching DELETE /deployments/{name}.
func (a *API) handleDeleteProject(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("project")
	if err := a.projects.Remove(name); err != nil {
		a.serveError(w, mapProjectError(err))
		return
	}
	a.logCaller(r, "project remove", name)
	w.WriteHeader(http.StatusNoContent)
}
