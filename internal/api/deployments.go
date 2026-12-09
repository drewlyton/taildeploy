package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"

	"github.com/drewlyton/taildeploy/internal/deploy"
	"github.com/drewlyton/taildeploy/internal/reconcile"
	"github.com/drewlyton/taildeploy/internal/spec"
	"github.com/drewlyton/taildeploy/internal/store"
)

type createRequest struct {
	Project   string     `json:"project"`
	Branch    string     `json:"branch"`
	Name      string     `json:"name"`
	Ephemeral *bool      `json:"ephemeral"`
	Temporary *bool      `json:"temporary"`
	TTLDays   int        `json:"ttl_days"`
	Build     spec.Build `json:"build"`
	Run       spec.Run   `json:"run"`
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
// is synchronous and none of it is a build: it delegates to the one creation
// receiver (deploy.Create), which resolves the branch (default when omitted),
// derives the name, merges the requested build/run over the project's fallback,
// resolves the ref (one ls-remote), allocates the stable port block, and writes
// a building record. The build itself is dispatched afterwards and the response
// does not wait for it.
func (a *API) handleCreateDeployment(w http.ResponseWriter, r *http.Request) {
	var req createRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		a.serveError(w, errBadRequestf("malformed JSON body"))
		return
	}

	rec, err := a.deployer.Create(r.Context(), deploy.Request{
		Project:   req.Project,
		Branch:    req.Branch,
		Name:      req.Name,
		Ephemeral: req.Ephemeral,
		Temporary: req.Temporary,
		TTLDays:   req.TTLDays,
		Build:     req.Build,
		Run:       req.Run,
	})
	if err != nil {
		a.serveError(w, mapCreateError(err))
		return
	}

	// Publish the building event before answering: the 201 is the API's
	// own state write, exactly as reconcile emits its own transitions.
	a.hub.Transition(rec.Name, string(store.StateBuilding), "", rec.Commit, rec.UpdatedAt)

	writeJSON(w, http.StatusCreated, present(rec))

	a.logCaller(r, "create", rec.Name)

	// The build outlives the request, so it gets its own context and rides the
	// per-name job slot rather than the request's lifecycle.
	ctx := context.Background()
	go func() {
		_ = a.jobs.Run(rec.Name, func() error {
			_, err := a.upFn(ctx, rec.Project, rec.Ref, rec.Name)
			return err
		})
	}()
}

// mapCreateError turns the deploy package's sentinels into the API's typed
// errors, with a message a human can act on. Anything unrecognized is left for
// classify (a 500, logged not shipped).
func mapCreateError(err error) error {
	switch {
	case errors.Is(err, deploy.ErrProjectRequired):
		return errBadRequestf("project is required")
	case errors.Is(err, deploy.ErrUnknownProject):
		return errNotFoundf("%v", err)
	case errors.Is(err, deploy.ErrNameInUse):
		return errConflictf("%v", err)
	case errors.Is(err, deploy.ErrInvalidName),
		errors.Is(err, deploy.ErrNoCommand),
		errors.Is(err, deploy.ErrRelativeCommand),
		errors.Is(err, deploy.ErrInvalidTTL),
		errors.Is(err, deploy.ErrInvalidEnv):
		return errInvalidf("%v", err)
	default:
		return err
	}
}

// handleRedeploy answers POST /deployments/{name}/redeploy. It atomically
// re-enters the building state (with the guard inside store.Update's fn, so a
// concurrent stop is never reversed and two redeploys never queue) and then
// dispatches the rebuild asynchronously.
func (a *API) handleRedeploy(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")

	if _, err := a.store.Get(name); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			a.serveError(w, errNotFoundf("no deployment named %q", name))
			return
		}
		a.serveError(w, err)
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

// handleResume answers POST /deployments/{name}/resume. It synchronously
// claims a stopped deployment for revival and then dispatches the rebuild
// asynchronously. The claim is the one write that may leave a deliberately
// stopped record (orch.BeginResume, atomic under the store lock), so a live or
// in-flight deployment is a 409 and is never silently restarted, while the poll
// and recovery still never revive a stop. The node, its URL, and the port block
// are reused, so the URL does not change.
func (a *API) handleResume(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")

	// BeginResume is the claim: it atomically moves a stopped record to building
	// and refuses anything else. The refusal is a conflict by error identity, not
	// by re-reading the record — a concurrent stop or delete can change what a
	// re-read sees, but the claim genuinely failed, so the code stays a 409
	// rather than becoming a 500. The re-read only names the state in the
	// message, when it still can.
	building, err := a.orch.BeginResume(name)
	switch {
	case errors.Is(err, store.ErrNotFound):
		a.serveError(w, errNotFoundf("no deployment named %q", name))
		return
	case errors.Is(err, reconcile.ErrNotStopped):
		state := "not stopped"
		if cur, gerr := a.store.Get(name); gerr == nil {
			state = string(cur.State)
		}
		a.serveError(w, errConflictf("deployment %q is %s, only a stopped deployment can be resumed", name, state))
		return
	case err != nil:
		a.serveError(w, err)
		return
	}

	// BeginResume publishes the building transition itself (it is the state
	// writer, like Up and Down), so the handler does not emit a second one.
	writeJSON(w, http.StatusOK, present(building))

	a.logCaller(r, "resume", name)

	ctx := context.Background()
	go func() {
		_ = a.jobs.Run(name, func() error {
			_, err := a.resumeFn(ctx, name)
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
