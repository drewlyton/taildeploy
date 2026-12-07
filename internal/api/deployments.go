package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"

	"github.com/drewlyton/taildeploy/internal/config"
	"github.com/drewlyton/taildeploy/internal/git"
	"github.com/drewlyton/taildeploy/internal/naming"
	"github.com/drewlyton/taildeploy/internal/store"
)

type createRequest struct {
	Repo string `json:"repo"`
	Ref  string `json:"ref"`
	Name string `json:"name"`
}

// handleListDeployments answers GET /deployments with every record, presented
// and sorted by name (store.List's order), as an array that is never null.
func (a *API) handleListDeployments(w http.ResponseWriter, r *http.Request) {
	ds, err := a.store.List()
	if err != nil {
		a.serveError(w, err)
		return
	}
	out := make([]deploymentJSON, 0, len(ds))
	for _, d := range ds {
		out = append(out, present(d))
	}
	writeJSON(w, http.StatusOK, out)
}

// handleGetDeployment answers GET /deployments/{name} with one record.
func (a *API) handleGetDeployment(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	d, err := a.store.Get(name)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			a.serveError(w, errNotFoundf("no deployment named %q", name))
			return
		}
		a.serveError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, present(d))
}

// handleCreateDeployment answers POST /deployments. Every step before the 201
// is synchronous and none of it is a build: validate, derive kind and name,
// resolve the ref (one ls-remote), allocate the stable port block, and write a
// building record. The build itself is dispatched afterwards and the response
// does not wait for it.
func (a *API) handleCreateDeployment(w http.ResponseWriter, r *http.Request) {
	var req createRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		a.serveError(w, errBadRequestf("malformed JSON body"))
		return
	}
	repo, ref := req.Repo, req.Ref
	if repo == "" {
		a.serveError(w, errBadRequestf("repo is required"))
		return
	}
	if ref == "" {
		a.serveError(w, errBadRequestf("ref is required"))
		return
	}

	crepo, ok := a.cfg.Repo(repo)
	if !ok {
		a.serveError(w, errNotFoundf("no repo named %q", repo))
		return
	}

	kind, err := crepo.Kind()
	if err != nil {
		a.serveError(w, errInvalidf("repo %q: %v", repo, err))
		return
	}
	if kind != config.KindProcess {
		a.serveError(w, errInvalidf("repo %q is %q, only %q deployments are supported", repo, kind, config.KindProcess))
		return
	}

	name := req.Name
	if name == "" {
		name = naming.NodeName(repo, ref)
	}
	if name == "" {
		a.serveError(w, errInvalidf("could not derive a deployment name for repo %q ref %q", repo, ref))
		return
	}
	if naming.Slug(name) != name {
		a.serveError(w, errInvalidf("deployment name %q is not a clean label (use %q)", name, naming.Slug(name)))
		return
	}
	if name == "ui" {
		a.serveError(w, errInvalidf("deployment name %q is reserved", name))
		return
	}

	if _, err := a.store.Get(name); err == nil {
		a.serveError(w, errConflictf("name %q is already in use", name))
		return
	} else if !errors.Is(err, store.ErrNotFound) {
		a.serveError(w, err)
		return
	}

	mirror, err := git.EnsureMirror(r.Context(), a.cfg.StateDir, repo, crepo.URL)
	if err != nil {
		a.serveError(w, err)
		return
	}
	commit, err := mirror.Resolve(r.Context(), ref)
	if err != nil {
		if errors.Is(err, git.ErrNoRef) {
			a.serveError(w, errInvalidf("ref %q not found in repo %q", ref, repo))
			return
		}
		a.serveError(w, err)
		return
	}

	block, err := a.ports.Block(name, crepo.Run.Ports)
	if err != nil {
		a.serveError(w, err)
		return
	}

	now := a.now()
	rec := store.Deployment{
		Name:      name,
		Repo:      repo,
		Ref:       ref,
		Commit:    commit,
		Kind:      string(config.KindProcess),
		State:     store.StateBuilding,
		Ports:     block,
		Tag:       a.cfg.Tag,
		Tracked:   ref != "",
		CreatedAt: now,
		UpdatedAt: now,
	}
	if err := a.store.Put(rec); err != nil {
		if errors.Is(err, store.ErrTerminal) {
			a.serveError(w, errConflictf("name %q is already in use", name))
			return
		}
		// The record was not written, so the block just allocated is orphaned —
		// but only release it when no other record owns the name. The ErrTerminal
		// case above deliberately keeps it: a concurrent create won the name and
		// its record references the same block.
		if _, gerr := a.store.Get(name); errors.Is(gerr, store.ErrNotFound) {
			_ = a.ports.Release(name)
		}
		a.serveError(w, err)
		return
	}

	// Publish the building event before answering: the 201 is the API's
	// own state write, exactly as reconcile emits its own transitions.
	a.hub.Transition(name, string(store.StateBuilding), "", commit, now)

	writeJSON(w, http.StatusCreated, present(rec))

	a.logCaller(r, "create", name)

	// The build outlives the request, so it gets its own context and rides the
	// per-name job slot rather than the request's lifecycle.
	ctx := context.Background()
	go func() {
		_ = a.jobs.Run(name, func() error {
			_, err := a.upFn(ctx, repo, ref, name)
			return err
		})
	}()
}

// handleRedeploy answers POST /deployments/{name}/redeploy. It atomically
// re-enters the building state (with the guard inside store.Update's fn, so a
// concurrent stop is never reversed and two redeploys never queue) and then
// dispatches the rebuild asynchronously.
func (a *API) handleRedeploy(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")

	rec, err := a.store.Get(name)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			a.serveError(w, errNotFoundf("no deployment named %q", name))
			return
		}
		a.serveError(w, err)
		return
	}
	if rec.Kind != string(config.KindProcess) {
		a.serveError(w, errInvalidf("deployment %q is %q, only %q deployments can be redeployed", name, rec.Kind, config.KindProcess))
		return
	}

	now := a.now()
	var conflictingState store.State
	building, err := a.store.Update(name, true, func(cur *store.Deployment) error {
		switch cur.State {
		case store.StateBuilding, store.StateStarting, store.StateStopped:
			conflictingState = cur.State
			return errConflict
		}
		cur.State = store.StateBuilding
		cur.Error = ""
		cur.UpdatedAt = now
		return nil
	})
	if err != nil {
		if errors.Is(err, errConflict) {
			a.serveError(w, errConflictf("deployment %q is %s", name, conflictingState))
			return
		}
		if errors.Is(err, store.ErrNotFound) {
			a.serveError(w, errNotFoundf("no deployment named %q", name))
			return
		}
		a.serveError(w, err)
		return
	}

	a.hub.Transition(name, string(store.StateBuilding), building.URL, building.Commit, now)

	writeJSON(w, http.StatusOK, present(building))

	a.logCaller(r, "redeploy", name)

	ctx := context.Background()
	go func() {
		_ = a.jobs.Run(name, func() error {
			_, err := a.redeployFn(ctx, name)
			return err
		})
	}()
}

// handleStop answers POST /deployments/{name}/stop. Stopping is synchronous
// and idempotent: an already-stopped deployment is a 200, not an error.
func (a *API) handleStop(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")

	if _, err := a.store.Get(name); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			a.serveError(w, errNotFoundf("no deployment named %q", name))
			return
		}
		a.serveError(w, err)
		return
	}

	if err := a.orch.Down(r.Context(), name); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			a.serveError(w, errNotFoundf("no deployment named %q", name))
			return
		}
		a.serveError(w, err)
		return
	}

	rec, err := a.store.Get(name)
	if err != nil {
		a.serveError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, present(rec))
	a.logCaller(r, "stop", name)
}

// handleRestart answers POST /deployments/{name}/restart. Restarting is
// synchronous and never writes state; it refuses anything but a live process
// deployment.
func (a *API) handleRestart(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")

	rec, err := a.store.Get(name)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			a.serveError(w, errNotFoundf("no deployment named %q", name))
			return
		}
		a.serveError(w, err)
		return
	}
	if rec.Kind != string(config.KindProcess) {
		a.serveError(w, errInvalidf("deployment %q is %q, only %q deployments can be restarted", name, rec.Kind, config.KindProcess))
		return
	}
	if rec.State != store.StateLive {
		a.serveError(w, errConflictf("deployment %q is %s, only a live deployment can be restarted", name, rec.State))
		return
	}

	restarted, err := a.orch.Restart(r.Context(), name)
	if err != nil {
		// A concurrent stop can land between the live check above and the
		// orchestrator's own re-read, making a plain (non-sentinel) error. Re-read
		// to choose the honest code: a deployment that is no longer live is a
		// conflict, not an internal error.
		if cur, gerr := a.store.Get(name); gerr == nil && cur.State != store.StateLive {
			a.serveError(w, errConflictf("deployment %q is %s, only a live deployment can be restarted", name, cur.State))
			return
		}
		a.serveError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, present(restarted))
	a.logCaller(r, "restart", name)
}

// handleDelete answers DELETE /deployments/{name}. Deletion is synchronous;
// after the orchestrator removes the record it publishes the removed event and
// answers 204 with no body.
func (a *API) handleDelete(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")

	rec, err := a.store.Get(name)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			a.serveError(w, errNotFoundf("no deployment named %q", name))
			return
		}
		a.serveError(w, err)
		return
	}
	// Refuse to delete a deployment that is mid-flight: its in-flight build/start
	// would then race the removal and could resurrect the record. Same guard as
	// restart/redeploy. A live/failed/stopped deployment is deletable.
	if rec.State == store.StateBuilding || rec.State == store.StateStarting {
		a.serveError(w, errConflictf("deployment %q is %s, stop it before deleting", name, rec.State))
		return
	}

	if err := a.orch.Delete(r.Context(), name); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			a.serveError(w, errNotFoundf("no deployment named %q", name))
			return
		}
		a.serveError(w, err)
		return
	}

	a.hub.Removed(name)
	a.logCaller(r, "delete", name)
	w.WriteHeader(http.StatusNoContent)
}
