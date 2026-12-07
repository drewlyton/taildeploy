// Package reconcile joins the leaf packages into the one behaviour the CLI
// exercises: reconcile a repository and ref into a live deployment.
//
// It is the first layer that knows about config shape. Everything below it
// takes plain structs; everything above it (cmd/taildeploy) only supplies the
// configuration, the store, the allocator, and the two injectable seams
// (units.Manager and nodes.Manager). That is what lets this layer be driven
// entirely by fakes in tests — no systemd and no tailnet are needed.
//
// The startup order is load-bearing (docs/03-runtime.md) and is reproduced
// here with the build in front, so a failed build never leaves a half-started
// deployment:
//
//	resolve repo + kind → derive name → reuse existing URL if the node is
//	active → ensure mirror → resolve commit → build if absent → allocate the
//	port block → start the node and read its URL → write starting → start the
//	app → probe readiness → write live.
package reconcile

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"github.com/drewlyton/taildeploy/internal/build"
	"github.com/drewlyton/taildeploy/internal/config"
	"github.com/drewlyton/taildeploy/internal/git"
	"github.com/drewlyton/taildeploy/internal/naming"
	"github.com/drewlyton/taildeploy/internal/nodes"
	"github.com/drewlyton/taildeploy/internal/ports"
	"github.com/drewlyton/taildeploy/internal/store"
	"github.com/drewlyton/taildeploy/internal/units"
)

// ErrNotImplemented reports that a deployment kind exists in the config type
// system but has no reconcile path yet. Phase 1 supports only KindProcess.
var ErrNotImplemented = errors.New("reconcile: deployment kind not implemented in phase 1")

// Options is everything the orchestrator needs besides the repository itself.
// Units and Nodes are the injectable seams; Config is the only place this
// package accepts anything config-shaped.
type Options struct {
	Config    *config.Config
	Store     *store.Store
	Ports     *ports.Allocator
	Units     units.Manager
	Nodes     nodes.Manager
	BuildsDir string
	Logf      func(format string, a ...any)
}

// Orchestrator turns a repo, ref, and name into a live deployment and back
// into a stopped one. The zero value is not usable; obtain one with New.
type Orchestrator struct {
	cfg       *config.Config
	store     *store.Store
	ports     *ports.Allocator
	units     units.Manager
	nodes     nodes.Manager
	buildsDir string
	logf      func(format string, a ...any)
}

// New builds an Orchestrator. BuildsDir defaults to <StateDir>/builds and Logf
// defaults to a no-op, so tests never need to supply them.
func New(o Options) *Orchestrator {
	buildsDir := o.BuildsDir
	if buildsDir == "" {
		buildsDir = filepath.Join(o.Config.StateDir, "builds")
	}
	logf := o.Logf
	if logf == nil {
		logf = func(string, ...any) {}
	}
	return &Orchestrator{
		cfg:       o.Config,
		store:     o.Store,
		ports:     o.Ports,
		units:     o.Units,
		nodes:     o.Nodes,
		buildsDir: buildsDir,
		logf:      logf,
	}
}

// Up resolves repoName and ref, builds the commit if it is not already built,
// and brings up the application behind a tssp node, returning the live
// deployment record. name may be empty, in which case naming.NodeName derives
// it. Only KindProcess is supported in Phase 1.
func (o *Orchestrator) Up(ctx context.Context, repoName, ref, name string) (store.Deployment, error) {
	repo, ok := o.cfg.Repo(repoName)
	if !ok {
		return store.Deployment{}, fmt.Errorf("reconcile: unknown repo %q", repoName)
	}
	kind, err := repo.Kind()
	if err != nil {
		return store.Deployment{}, fmt.Errorf("reconcile: repo %q: %w", repoName, err)
	}
	if kind != config.KindProcess {
		return store.Deployment{}, fmt.Errorf("%w: repo %q is %q (phase 1 supports only %q)", ErrNotImplemented, repoName, kind, config.KindProcess)
	}

	name, err = o.resolveName(repo, ref, name)
	if err != nil {
		return store.Deployment{}, err
	}

	// Step 2: if a record exists, its port block and node state dir are reused
	// on principle (both are derived from name), and its stored URL is reused
	// when the node is still active. The URL is only ever read, never
	// recomputed.
	prev, prevErr := o.store.Get(name)
	var existing *store.Deployment
	switch {
	case prevErr == nil:
		existing = &prev
	case errors.Is(prevErr, store.ErrNotFound):
		existing = nil
	default:
		return store.Deployment{}, fmt.Errorf("reconcile: read deployment %q: %w", name, prevErr)
	}

	// Step 3: ensure the mirror and resolve the ref to a commit.
	o.logf("reconcile: %s: ensure mirror for %s", name, repo.URL)
	mirror, err := git.EnsureMirror(ctx, o.cfg.StateDir, repo.Name, repo.URL)
	if err != nil {
		return store.Deployment{}, err
	}
	commit, err := mirror.Resolve(ctx, ref)
	if err != nil {
		return store.Deployment{}, err
	}
	if commit == "" {
		return store.Deployment{}, fmt.Errorf("reconcile: repo %q ref %q resolved to an empty commit", repoName, ref)
	}

	// Step 4: build before swap. A build failure marks the deployment failed
	// and returns — nothing is started, and any running release is left alone.
	builtNow := false
	if !build.Exists(o.buildsDir, repo.Name, commit) {
		o.logf("reconcile: %s: building %s@%s", name, repo.Name, commit)
		srcDir := filepath.Join(o.buildsDir, repo.Name, commit, "src")
		if err := mirror.Checkout(ctx, commit, srcDir); err != nil {
			return store.Deployment{}, o.markFailed(name, repo, ref, commit, kind, nil, err)
		}
		spec := build.Spec{
			Root:    filepath.Join(o.buildsDir, repo.Name, commit),
			Dir:     srcDir,
			Ref:     ref,
			Before:  repo.Build.Before,
			Command: repo.Build.Command,
			Output:  repo.Build.Output,
		}
		if _, err := build.Run(ctx, o.buildsDir, repo.Name, commit, spec, false); err != nil {
			return store.Deployment{}, o.markFailed(name, repo, ref, commit, kind, nil, err)
		}
		builtNow = true
	}

	// Step 5: allocate or reuse the stable port block.
	block, err := o.ports.Block(name, repo.Run.Ports)
	if err != nil {
		return store.Deployment{}, err
	}
	if len(block) == 0 {
		return store.Deployment{}, fmt.Errorf("reconcile: port block for %q is empty", name)
	}

	// Step 6: start the node only when it is not already active with a known
	// stored URL. Read the URL (and applied tags) back, never predict them.
	//
	// nodeStarted marks that this call put a node unit in motion, so a later
	// failure tears it down again. A node that was already serving a release is
	// left alone.
	spec := o.nodeSpec(name, block[0])
	url := ""
	nodeStarted := false
	if existing != nil && existing.URL != "" {
		if active, aerr := o.nodes.Active(ctx, spec); aerr == nil && active {
			url = existing.URL
			o.logf("reconcile: %s: reusing active node URL %s", name, url)
		}
	}
	if url == "" {
		nodeStarted = true
		ready, err := o.nodes.Up(ctx, spec)
		if err != nil {
			return store.Deployment{}, o.fail(ctx, name, spec, nodeStarted, repo, ref, commit, kind, block, err)
		}
		if err := nodes.CheckTag(o.cfg.Tag, ready.Tags); err != nil {
			return store.Deployment{}, o.fail(ctx, name, spec, nodeStarted, repo, ref, commit, kind, block, err)
		}
		if ready.URL == "" {
			err := fmt.Errorf("reconcile: node %q reported an empty URL", name)
			return store.Deployment{}, o.fail(ctx, name, spec, nodeStarted, repo, ref, commit, kind, block, err)
		}
		url = ready.URL
	}

	// Step 7: write starting. On a fresh deployment there is no record, so it
	// is created; otherwise the record is updated in place (force because an
	// explicit `up` redeploys over failed/stopped, which is what makes
	// down-then-up reuse work).
	now := time.Now()
	setStarting := func(cur *store.Deployment) error {
		cur.Repo = repo.Name
		cur.Ref = ref
		cur.Commit = commit
		cur.Kind = string(kind)
		cur.State = store.StateStarting
		cur.URL = url
		cur.Ports = block
		cur.Tag = o.cfg.Tag
		cur.Error = ""
		cur.UpdatedAt = now
		return nil
	}
	// force permits leaving a state this Up found terminal (the down-then-up
	// case) but never overrides a record that became terminal while this Up was
	// running: that is a concurrent down, and docs/07 invariant 2 makes it
	// authoritative.
	force := existing != nil && existing.State.Terminal()
	if existing == nil {
		d := store.Deployment{Name: name, CreatedAt: now}
		if err := setStarting(&d); err != nil {
			return store.Deployment{}, err
		}
		if err := o.store.Put(d); err != nil {
			return store.Deployment{}, fmt.Errorf("reconcile: create deployment %q: %w", name, err)
		}
	} else if _, err := o.store.Update(name, force, setStarting); err != nil {
		return store.Deployment{}, o.fail(ctx, name, spec, nodeStarted, repo, ref, commit, kind, block, fmt.Errorf("write %q starting: %w", name, err))
	}

	// Step 8: start the application on the same ports, with the node's URL in
	// its environment.
	if err := o.runApp(ctx, repo, name, commit, block, url); err != nil {
		return store.Deployment{}, o.fail(ctx, name, spec, nodeStarted, repo, ref, commit, kind, block, err)
	}

	// Step 9: probe readiness. Any failure from here tears the deployment down
	// again and marks it failed.
	if err := units.Probe(ctx, block[0], repo.Run.Health, 30*time.Second); err != nil {
		return store.Deployment{}, o.fail(ctx, name, spec, nodeStarted, repo, ref, commit, kind, block, err)
	}

	// Step 10: live.
	liveNow := time.Now()
	live, err := o.store.Update(name, false, func(cur *store.Deployment) error {
		cur.State = store.StateLive
		cur.Error = ""
		cur.UpdatedAt = liveNow
		if builtNow {
			cur.BuiltAt = liveNow
		}
		return nil
	})
	if err != nil {
		return store.Deployment{}, o.fail(ctx, name, spec, nodeStarted, repo, ref, commit, kind, block, err)
	}
	o.logf("reconcile: %s: live at %s", name, live.URL)
	return live, nil
}

// Down stops the application unit then the node unit and writes stopped. The
// record, the port block, and the node state dir are all kept, so a later Up
// reuses the URL. Down on a missing record is store.ErrNotFound; Down on an
// already-stopped record succeeds.
func (o *Orchestrator) Down(ctx context.Context, name string) error {
	rec, err := o.store.Get(name)
	if err != nil {
		return fmt.Errorf("reconcile: down %q: %w", name, err)
	}
	if rec.State == store.StateStopped {
		return nil
	}

	if err := o.units.Stop(ctx, units.AppSpec{Deployment: name}.UnitName()); err != nil {
		return fmt.Errorf("reconcile: stop app for %q: %w", name, err)
	}
	if err := o.nodes.Down(ctx, nodes.Spec{Deployment: name, Name: name}); err != nil {
		return fmt.Errorf("reconcile: stop node for %q: %w", name, err)
	}

	_, err = o.store.Update(name, false, func(cur *store.Deployment) error {
		cur.State = store.StateStopped
		cur.Error = ""
		cur.UpdatedAt = time.Now()
		return nil
	})
	if err != nil {
		return fmt.Errorf("reconcile: write %q stopped: %w", name, err)
	}
	return nil
}

// Status returns the stored record for name.
func (o *Orchestrator) Status(ctx context.Context, name string) (store.Deployment, error) {
	d, err := o.store.Get(name)
	if err != nil {
		return store.Deployment{}, fmt.Errorf("reconcile: status %q: %w", name, err)
	}
	return d, nil
}

// resolveName derives a deployment name from repo and ref when none is given,
// and refuses a name that would not survive as a DNS label.
func (o *Orchestrator) resolveName(repo config.Repo, ref, name string) (string, error) {
	if name == "" {
		name = naming.NodeName(repo.Name, ref)
	}
	if name == "" {
		return "", fmt.Errorf("reconcile: empty deployment name derived for repo %q ref %q", repo.Name, ref)
	}
	if naming.Slug(name) != name {
		return "", fmt.Errorf("reconcile: deployment name %q is not a clean label (use %q); the node and unit names are derived from it verbatim", name, naming.Slug(name))
	}
	return name, nil
}

// nodeSpec assembles the node description from config and the allocated port.
// The node state directory is derived from name and therefore stable across
// releases, which is what keeps the URL stable.
func (o *Orchestrator) nodeSpec(name string, port int) nodes.Spec {
	return nodes.Spec{
		Deployment:  name,
		Name:        name,
		Port:        port,
		StateDir:    filepath.Join(o.cfg.StateDir, "nodes", name),
		AuthKeyFile: o.cfg.AuthKeyFile,
		Tag:         o.cfg.Tag,
		Identity:    o.cfg.Identity,
		// A preview is ephemeral: when it goes offline control reaps it, which
		// is what turns cleanup into a property of the system. Persistent
		// services are a later phase and will pass false here.
		Ephemeral: true,
	}
}

// runApp prepares the data directory and environment map, expands run.command
// to a literal argv (no shell), and starts the application unit.
func (o *Orchestrator) runApp(ctx context.Context, repo config.Repo, name, commit string, block []int, url string) error {
	dataDir := filepath.Join(o.cfg.StateDir, "deployments", name, "data")
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		return fmt.Errorf("reconcile: create data dir: %w", err)
	}

	env := make(map[string]string, len(block)+3)
	for i, p := range block {
		env[fmt.Sprintf("PORT%d", i)] = strconv.Itoa(p)
	}
	env["PORT"] = strconv.Itoa(block[0])
	env["DATA"] = dataDir
	env["PUBLIC_URL"] = url
	// The systemd user manager starts a unit with a minimal PATH that will not
	// contain the operator's toolchain — node under nvm, a Go toolchain under a
	// home directory, and so on — so `run.command` would resolve different
	// binaries from the build, or none at all. Carry this process's PATH into
	// the unit. An env_file can override it, because systemd lets
	// EnvironmentFile override Environment.
	if p := os.Getenv("PATH"); p != "" {
		env["PATH"] = p
	}

	envFile := repo.EnvFile
	if envFile == "" {
		envFile = filepath.Join(o.cfg.StateDir, "deployments", name, "env")
	}

	return o.units.RunApp(ctx, units.AppSpec{
		Deployment: name,
		WorkingDir: filepath.Join(o.buildsDir, repo.Name, commit, "src"),
		Args:       units.ExpandArgs(repo.Run.Command, env),
		Env:        env,
		EnvFile:    envFile,
		MemoryMax:  o.cfg.MemoryMax,
		CPUQuota:   o.cfg.CPUQuota,
		TasksMax:   o.cfg.TasksMax,
	})
}

// stopApp stops the application unit, best-effort (stopping is idempotent).
func (o *Orchestrator) stopApp(ctx context.Context, name string) {
	_ = o.units.Stop(ctx, units.AppSpec{Deployment: name}.UnitName())
}

// fail tears down whatever this Up started and records the failure. Stopping
// the application is best-effort and idempotent; the node is torn down only
// when this call started it, so a node that was already serving a release is
// left alone. It returns the wrapped cause for the caller to surface.
func (o *Orchestrator) fail(ctx context.Context, name string, nodeSpec nodes.Spec, nodeStarted bool, repo config.Repo, ref, commit string, kind config.Kind, block []int, cause error) error {
	o.stopApp(ctx, name)
	if nodeStarted {
		if err := o.nodes.Down(ctx, nodeSpec); err != nil {
			o.logf("reconcile: %s: stopping node after failure: %v", name, err)
		}
	}
	return o.markFailed(name, repo, ref, commit, kind, block, cause)
}

// markFailed persists state "failed" with cause, merging into an existing
// record (never clobbering its URL) and creating one when none exists. A fail
// write targets a terminal state, so it never needs the force flag. It returns
// an error wrapping cause so callers surface the real failure.
func (o *Orchestrator) markFailed(name string, repo config.Repo, ref, commit string, kind config.Kind, block []int, cause error) error {
	now := time.Now()
	setFailed := func(cur *store.Deployment) error {
		if cur.State == store.StateStopped {
			// A concurrent down won the race. A deliberate stop is not
			// relabelled a failure.
			return nil
		}
		cur.Repo = repo.Name
		cur.Ref = ref
		cur.Commit = commit
		cur.Kind = string(kind)
		cur.State = store.StateFailed
		cur.Error = cause.Error()
		cur.Tag = o.cfg.Tag
		cur.UpdatedAt = now
		if len(cur.Ports) == 0 && len(block) > 0 {
			cur.Ports = block
		}
		// URL intentionally untouched: never clobber a stored URL.
		return nil
	}

	_, uerr := o.store.Update(name, false, setFailed)
	if errors.Is(uerr, store.ErrNotFound) {
		d := store.Deployment{Name: name, CreatedAt: now}
		_ = setFailed(&d)
		if perr := o.store.Put(d); perr != nil {
			o.logf("reconcile: %s: failed to persist failed state: %v", name, perr)
			return fmt.Errorf("deployment %q failed: %w (persisting failed state: %v)", name, cause, perr)
		}
	} else if uerr != nil {
		o.logf("reconcile: %s: failed to persist failed state: %v", name, uerr)
		return fmt.Errorf("deployment %q failed: %w (persisting failed state: %v)", name, cause, uerr)
	}

	o.logf("reconcile: %s: failed: %v", name, cause)
	return fmt.Errorf("deployment %q failed: %w", name, cause)
}
