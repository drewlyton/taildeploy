// Package deploy is the single receiver of deployment creation requests.
//
// Every creation path goes through Service.Create: the HTTP API and the CLI
// both assemble a Request and hand it here. Create resolves the repo against
// repos.json, resolves the branch (the repo's default branch when none is
// given), derives or validates the deployment name, merges the requested
// build/run over the repo's overrides and the host defaults, resolves the
// commit, allocates the stable port block, and writes a `building` record.
//
// The record — not repos.json and not the config — is what the reconciler
// reads afterwards, so a deployment carries its own repo URL, build, and run.
// Persisting the URL is what lets a later redeploy survive the repo being
// removed from repos.json.
package deploy

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/drewlyton/taildeploy/internal/config"
	"github.com/drewlyton/taildeploy/internal/git"
	"github.com/drewlyton/taildeploy/internal/naming"
	"github.com/drewlyton/taildeploy/internal/ports"
	"github.com/drewlyton/taildeploy/internal/repos"
	"github.com/drewlyton/taildeploy/internal/spec"
	"github.com/drewlyton/taildeploy/internal/store"
	"github.com/drewlyton/taildeploy/internal/units"
)

// Request is one deployment creation request. Repo is the only required field:
// the build and start scripts may come from the repo's configured fallback, and
// everything else has a default.
type Request struct {
	// Repo is the configured repo name.
	Repo string
	// Branch is a branch or tag. Empty means the repo's default branch.
	Branch string
	// Name overrides the derived deployment name. Empty means derive it from
	// the repo (and branch): the repo name alone on the default branch,
	// "<repo>-<branch>" otherwise.
	Name string
	// Ephemeral is whether the node is registered as ephemeral. nil means true.
	Ephemeral *bool
	// Build and Run override the repo's configured fallback. An omitted
	// (nil/zero) field falls back to the repo.
	Build spec.Build
	Run   spec.Run
}

// Sentinel errors, wrapped with detail by Create. The API maps them to status
// codes; the CLI prints them.
var (
	ErrRepoRequired = errors.New("repo is required")
	ErrUnknownRepo  = errors.New("unknown repo")
	ErrInvalidName  = errors.New("invalid deployment name")
	ErrNameInUse    = errors.New("name is already in use")
	ErrNoCommand    = errors.New("run.command is required")
	// ErrInvalidEnv reports a run.env entry systemd cannot carry: a key that is
	// not a legal variable name, or a value with a control character.
	ErrInvalidEnv = errors.New("run.env is invalid")
	// ErrRelativeCommand reports a run.command whose first argument is a
	// relative path. systemd never resolves ExecStart's first token against
	// WorkingDirectory, so such a command fails at start with "Failed to find
	// executable" even though the build succeeded.
	ErrRelativeCommand = errors.New("run.command[0] is a relative path")
)

// Service creates deployments. The zero value is not usable; obtain one with
// New.
type Service struct {
	cfg   *config.Config
	repos *repos.Store
	store *store.Store
	ports *ports.Allocator
	now   func() time.Time
}

// New returns a creation service. now defaults to time.Now.
func New(cfg *config.Config, rs *repos.Store, st *store.Store, pa *ports.Allocator, now func() time.Time) *Service {
	if now == nil {
		now = time.Now
	}
	return &Service{cfg: cfg, repos: rs, store: st, ports: pa, now: now}
}

// Create validates a request, resolves its branch, name, commit, and port
// block, and persists a `building` record. It does not build anything: the
// caller dispatches the build and the response does not wait for it.
func (s *Service) Create(ctx context.Context, req Request) (store.Deployment, error) {
	if req.Repo == "" {
		return store.Deployment{}, ErrRepoRequired
	}
	repo, ok := s.repos.Get(req.Repo)
	if !ok {
		return store.Deployment{}, fmt.Errorf("%w: %q", ErrUnknownRepo, req.Repo)
	}

	// Merge the request's scripts over the repo's overrides and the host
	// defaults: the request wins, then the repo, then [defaults.*].
	build := mergeBuild(repo.EffectiveBuild(s.cfg.Defaults.Build), req.Build)
	run := mergeRun(repo.EffectiveRun(s.cfg.Defaults.Run), req.Run)
	if run.Ports == 0 {
		run.Ports = 1
	}

	// A deployment is a process behind a node: without a run command there is
	// nothing to start.
	if len(run.Command) == 0 {
		return store.Deployment{}, fmt.Errorf("%w: repo %q is not deployable without one", ErrNoCommand, repo.Name)
	}
	if err := validateCommand(run.Command); err != nil {
		return store.Deployment{}, err
	}
	// A declared value becomes an Environment= line in the unit. Refuse one
	// systemd could not carry here, before a build, rather than leaving a unit
	// that fails to load.
	if err := units.ValidateEnv(run.Env); err != nil {
		return store.Deployment{}, fmt.Errorf("%w: %v", ErrInvalidEnv, err)
	}

	// Resolve the branch before the name: on the default branch the name is the
	// repo alone, so we must know whether the requested branch is the default.
	// Resolution is remote-only: a URL-only Mirror ls-remotes the ref, and
	// nothing about this repo is written under the state directory.
	mirror := git.Mirror{URL: repo.URL}
	defaultBranch, err := mirror.DefaultBranch(ctx)
	if err != nil {
		return store.Deployment{}, err
	}
	branch := req.Branch
	if branch == "" {
		branch = defaultBranch
	}
	isDefault := trimRef(branch) == defaultBranch

	name := req.Name
	if name == "" {
		if isDefault {
			name = naming.NodeName(repo.Name, "")
		} else {
			name = naming.NodeName(repo.Name, branch)
		}
	}
	if err := validateName(name); err != nil {
		return store.Deployment{}, err
	}
	if _, err := s.store.Get(name); err == nil {
		return store.Deployment{}, fmt.Errorf("%w: %q", ErrNameInUse, name)
	} else if !errors.Is(err, store.ErrNotFound) {
		return store.Deployment{}, err
	}

	resolved, err := mirror.Resolve(ctx, branch)
	if err != nil {
		return store.Deployment{}, err
	}
	commit := resolved.SHA

	block, err := s.ports.Block(name, run.Ports)
	if err != nil {
		return store.Deployment{}, err
	}

	ephemeral := true
	if req.Ephemeral != nil {
		ephemeral = *req.Ephemeral
	}

	now := s.now()
	rec := store.Deployment{
		Name:      name,
		Repo:      repo.Name,
		RepoURL:   repo.URL,
		Ref:       branch,
		Commit:    commit,
		State:     store.StateBuilding,
		Build:     build,
		Run:       run,
		Ephemeral: ephemeral,
		Ports:     block,
		Tag:       s.cfg.Tag,
		Tracked:   true,
		CreatedAt: now,
		UpdatedAt: now,
	}
	if err := s.store.Put(rec); err != nil {
		if errors.Is(err, store.ErrTerminal) {
			return store.Deployment{}, fmt.Errorf("%w: %q", ErrNameInUse, name)
		}
		// The record was not written, so the block just allocated is orphaned —
		// but release it only when no other record owns the name. A concurrent
		// create that won the name references the same block, so keep it then.
		if _, gerr := s.store.Get(name); errors.Is(gerr, store.ErrNotFound) {
			_ = s.ports.Release(name)
		}
		return store.Deployment{}, err
	}
	return rec, nil
}

// validateCommand refuses a run.command whose first argument is a relative
// path. systemd resolves ExecStart's first token as an absolute path or a bare
// name on PATH and never against WorkingDirectory, so "../devcontrol" fails at
// start ("Failed to find executable") even when the build that wrote it
// succeeded. A bare name ("go") and an absolute path are both legal; a token
// that starts with a ${PLACEHOLDER} is left to expansion, because the
// placeholders that name a directory (${RELEASE}, ${SRC}, ${DATA}) expand to
// absolute paths.
func validateCommand(argv []string) error {
	if len(argv) == 0 {
		return nil
	}
	first := argv[0]
	if !strings.Contains(first, "/") || filepath.IsAbs(first) || strings.HasPrefix(first, "${") {
		return nil
	}
	return fmt.Errorf("%w: %q; systemd resolves the first argument as an absolute path or a bare name on PATH, never against the working directory. Use ${RELEASE}/<binary>, ${SRC}/<script>, or an explicit [\"/bin/sh\",\"-c\",\"...\"]", ErrRelativeCommand, first)
}

// validateName refuses a name that would not be a clean DNS label, and the
// reserved name "ui" (the daemon's own node unit).
func validateName(name string) error {
	if name == "" {
		return fmt.Errorf("%w: empty", ErrInvalidName)
	}
	if name == "ui" {
		return fmt.Errorf("%w: %q is reserved for the daemon's own node", ErrInvalidName, name)
	}
	if naming.Slug(name) != name {
		return fmt.Errorf("%w: %q is not a clean label (use %q)", ErrInvalidName, name, naming.Slug(name))
	}
	return nil
}

// trimRef strips a fully qualified refs/heads/ prefix so a branch named either
// way compares equal to the default branch.
func trimRef(ref string) string {
	return strings.TrimPrefix(strings.TrimSpace(ref), "refs/heads/")
}

// mergeBuild layers a requested build onto the repo's fallback. An omitted
// field (nil slice) falls back; an explicitly empty array cancels.
func mergeBuild(base, over spec.Build) spec.Build {
	if over.Command != nil {
		base.Command = over.Command
	}
	if over.Before != nil {
		base.Before = over.Before
	}
	return base
}

// mergeRun layers a requested run onto the repo's fallback, as mergeBuild does.
// env is merged key by key: a key the request declares wins over the repo's.
func mergeRun(base, over spec.Run) spec.Run {
	if over.Command != nil {
		base.Command = over.Command
	}
	if over.Ports != 0 {
		base.Ports = over.Ports
	}
	if over.Health != "" {
		base.Health = over.Health
	}
	base.Env = spec.MergeEnv(base.Env, over.Env)
	return base
}
