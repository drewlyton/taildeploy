// Package api is the daemon's HTTP surface. It presents deployments and
// projects as JSON, streams logs and state-change events, and turns
// mutating requests into calls on the reconciler.
//
// The package is deliberately thin: it owns the wire format, the identity
// gating, the async create/redeploy dispatch, and the non-blocking log paths.
// Every state write below it goes through store.Put/Update or the
// orchestrator, never around them.
package api

import (
	"context"
	"errors"
	"net/http"
	"path/filepath"
	"time"

	"github.com/drewlyton/taildeploy/internal/config"
	"github.com/drewlyton/taildeploy/internal/deploy"
	"github.com/drewlyton/taildeploy/internal/events"
	"github.com/drewlyton/taildeploy/internal/jobs"
	"github.com/drewlyton/taildeploy/internal/ports"
	"github.com/drewlyton/taildeploy/internal/projects"
	"github.com/drewlyton/taildeploy/internal/reconcile"
	"github.com/drewlyton/taildeploy/internal/store"
	"github.com/drewlyton/taildeploy/internal/units"
)

// Options is everything the API needs besides the request itself. Config,
// Store, Ports, Projects, Orch, Units, Hub, and Jobs are required; BuildsDir,
// Logf, and Now have defaults.
type Options struct {
	Config    *config.Config
	Store     *store.Store
	Ports     *ports.Allocator
	Projects  *projects.Store
	Orch      *reconcile.Orchestrator // already wired with the seams
	Units     units.Manager           // Journal / JournalUnit / Follow for logs
	Hub       *events.Hub
	Jobs      *jobs.Runner
	BuildsDir string // defaults to <StateDir>/builds
	Logf      func(format string, a ...any)
	Now       func() time.Time // defaults to time.Now; tests override
}

// API serves the deployment HTTP endpoints. Obtain one with New.
type API struct {
	cfg       *config.Config
	store     *store.Store
	ports     *ports.Allocator
	projects  *projects.Store
	orch      *reconcile.Orchestrator
	units     units.Manager
	hub       *events.Hub
	jobs      *jobs.Runner
	deployer  *deploy.Service
	buildsDir string
	logf      func(format string, a ...any)
	now       func() time.Time

	// upFn, redeployFn, and resumeFn are the seams that keep the async
	// invariants deterministic in tests: they default to wrapping
	// orch.Up/orch.Redeploy/orch.Resume and can be swapped for a stub that
	// blocks on a channel.
	upFn       func(ctx context.Context, project, ref, name string) (store.Deployment, error)
	redeployFn func(ctx context.Context, name string) (store.Deployment, error)
	resumeFn   func(ctx context.Context, name string) (store.Deployment, error)
}

// New validates the required options, applies defaults, and returns a ready
// API. It fails rather than half-build when a required dependency is missing.
func New(o Options) (*API, error) {
	switch {
	case o.Config == nil:
		return nil, errors.New("api: Config is required")
	case o.Store == nil:
		return nil, errors.New("api: Store is required")
	case o.Ports == nil:
		return nil, errors.New("api: Ports is required")
	case o.Projects == nil:
		return nil, errors.New("api: Projects is required")
	case o.Orch == nil:
		return nil, errors.New("api: Orch is required")
	case o.Units == nil:
		return nil, errors.New("api: Units is required")
	case o.Hub == nil:
		return nil, errors.New("api: Hub is required")
	case o.Jobs == nil:
		return nil, errors.New("api: Jobs is required")
	}

	buildsDir := o.BuildsDir
	if buildsDir == "" {
		buildsDir = filepath.Join(o.Config.StateDir, "builds")
	}
	logf := o.Logf
	if logf == nil {
		logf = func(string, ...any) {}
	}
	now := o.Now
	if now == nil {
		now = time.Now
	}

	a := &API{
		cfg:       o.Config,
		store:     o.Store,
		ports:     o.Ports,
		projects:  o.Projects,
		orch:      o.Orch,
		units:     o.Units,
		hub:       o.Hub,
		jobs:      o.Jobs,
		deployer:  deploy.New(o.Config, o.Projects, o.Store, o.Ports, now),
		buildsDir: buildsDir,
		logf:      logf,
		now:       now,
	}
	a.upFn = func(ctx context.Context, project, ref, name string) (store.Deployment, error) {
		return a.orch.Up(ctx, project, ref, name)
	}
	a.redeployFn = func(ctx context.Context, name string) (store.Deployment, error) {
		return a.orch.Redeploy(ctx, name)
	}
	a.resumeFn = func(ctx context.Context, name string) (store.Deployment, error) {
		return a.orch.Resume(ctx, name)
	}
	return a, nil
}

// Handler returns the API's request router. It uses Go 1.22 method+path
// patterns without the /api prefix; cmd mounts it with
// http.StripPrefix("/api", h) at "/api/".
func (a *API) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /me", a.handleMe)
	mux.HandleFunc("GET /projects", a.handleProjects)
	mux.HandleFunc("POST /projects", a.handleCreateProject)
	mux.HandleFunc("GET /projects/{project}", a.handleGetProject)
	mux.HandleFunc("PUT /projects/{project}", a.handleUpdateProject)
	mux.HandleFunc("DELETE /projects/{project}", a.handleDeleteProject)
	mux.HandleFunc("GET /projects/{project}/refs", a.handleRefs)
	mux.HandleFunc("GET /deployments", a.handleListDeployments)
	mux.HandleFunc("POST /deployments", a.handleCreateDeployment)
	mux.HandleFunc("GET /deployments/{name}", a.handleGetDeployment)
	mux.HandleFunc("POST /deployments/{name}/restart", a.handleRestart)
	mux.HandleFunc("POST /deployments/{name}/redeploy", a.handleRedeploy)
	mux.HandleFunc("POST /deployments/{name}/resume", a.handleResume)
	mux.HandleFunc("POST /deployments/{name}/stop", a.handleStop)
	mux.HandleFunc("DELETE /deployments/{name}", a.handleDelete)
	mux.HandleFunc("GET /deployments/{name}/logs", a.handleLogs)
	mux.HandleFunc("GET /events", a.handleEvents)
	mux.HandleFunc("GET /health", a.handleHealth)
	return mux
}

// logCaller records who made a mutating request, but only when identity
// injection is on. When it is off the daemon must not read the identity
// headers at all — the node strips client-supplied copies only when started
// with --identity, so reading them otherwise lets any peer forge a login.
func (a *API) logCaller(r *http.Request, action, target string) {
	if !a.cfg.Identity {
		return
	}
	login := r.Header.Get("Tailscale-User-Login")
	a.logf("api: %s %q by %s", action, target, login)
}
