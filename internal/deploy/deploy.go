// Package deploy is the single receiver of deployment creation requests.
//
// Every creation path goes through Service.Create: the HTTP API and the CLI
// both assemble a Request and hand it here. Create resolves the project against
// projects.json, resolves the branch (the project's default branch when none is
// given), derives or validates the deployment name, merges the requested
// build/run over the project's, resolves the
// commit, allocates the stable port block, and writes a `building` record.
//
// The record — not projects.json and not the config — is what the reconciler
// reads afterwards, so a deployment carries its own project URL, build, and run.
// Persisting the URL is what lets a later redeploy survive the project being
// removed from projects.json.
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
	"github.com/drewlyton/taildeploy/internal/projects"
	"github.com/drewlyton/taildeploy/internal/spec"
	"github.com/drewlyton/taildeploy/internal/store"
	"github.com/drewlyton/taildeploy/internal/units"
)

// Request is one deployment creation request. Project is the only required field:
// the build and start scripts may come from the project, and everything else has
// a default.
type Request struct {
	// Project is the configured project name.
	Project string
	// Branch is a branch or tag. Empty means the project's default branch.
	Branch string
	// Name overrides the derived deployment name. Empty means derive it from
	// the project (and branch): the project name alone on the default branch,
	// "<project>-<branch>" otherwise.
	Name string
	// Ephemeral is whether the node is registered as ephemeral. nil means true.
	Ephemeral *bool
	// Temporary marks the deployment as temporary: it is stopped when its TTL
	// passes (it is not deleted, so it stays resumable) and it is not brought
	// back after a reboot. nil means inherit the project's default, which is
	// false when it has none. TTLDays is its lifetime in days; zero means
	// inherit, and it is ignored when the effective temporary is false.
	Temporary *bool
	TTLDays   int
	// Build and Run override the project's declared scripts. An omitted
	// (nil/zero) field falls back to the project.
	Build spec.Build
	Run   spec.Run
}

// DefaultTTLDays is the lifetime of a temporary deployment when the request
// does not name one: seven days. It mirrors store.DefaultTTLDays, which is
// where the record-level default lives.
const DefaultTTLDays = store.DefaultTTLDays

// Sentinel errors, wrapped with detail by Create. The API maps them to status
// codes; the CLI prints them.
var (
	ErrProjectRequired = errors.New("project is required")
	ErrUnknownProject  = errors.New("unknown project")
	ErrInvalidName     = errors.New("invalid deployment name")
	ErrNameInUse       = errors.New("name is already in use")
	ErrNoCommand       = errors.New("run.command is required")
	// ErrInvalidEnv reports a run.env entry systemd cannot carry: a key that is
	// not a legal variable name, or a value with a control character.
	ErrInvalidEnv = errors.New("run.env is invalid")
	// ErrRelativeCommand reports a run.command whose first argument is a
	// relative path. systemd never resolves ExecStart's first token against
	// WorkingDirectory, so such a command fails at start with "Failed to find
	// executable" even though the build succeeded.
	ErrRelativeCommand = errors.New("run.command[0] is a relative path")
	// ErrInvalidTTL reports a negative temporary lifetime.
	ErrInvalidTTL = errors.New("ttl_days must not be negative")
)

// Service creates deployments. The zero value is not usable; obtain one with
// New.
type Service struct {
	cfg      *config.Config
	projects *projects.Store
	store    *store.Store
	ports    *ports.Allocator
	now      func() time.Time
}

// New returns a creation service. now defaults to time.Now.
func New(cfg *config.Config, rs *projects.Store, st *store.Store, pa *ports.Allocator, now func() time.Time) *Service {
	if now == nil {
		now = time.Now
	}
	return &Service{cfg: cfg, projects: rs, store: st, ports: pa, now: now}
}

// Create validates a request, resolves its branch, name, commit, and port
// block, and persists a `building` record. It does not build anything: the
// caller dispatches the build and the response does not wait for it.
func (s *Service) Create(ctx context.Context, req Request) (store.Deployment, error) {
	if req.Project == "" {
		return store.Deployment{}, ErrProjectRequired
	}
	project, ok := s.projects.Get(req.Project)
	if !ok {
		return store.Deployment{}, fmt.Errorf("%w: %q", ErrUnknownProject, req.Project)
	}

	// Merge the request's scripts over the project's: the request wins, then the
	// project. There is no host command default — [defaults.run] supplies only
	// the health path.
	build := spec.MergeBuild(project.EffectiveBuild(), req.Build)
	run := spec.MergeRun(project.EffectiveRun(s.cfg.Defaults.Run), req.Run)

	// A deployment is a process behind a node: without a run command there is
	// nothing to start, and there is no host default to fall back to. The API
	// refuses such a project when it is written; this catches one added by the
	// CLI or a hand-edited projects.json.
	if len(run.Command) == 0 {
		return store.Deployment{}, fmt.Errorf("%w: project %q must declare run.command; there is no host default", ErrNoCommand, project.Name)
	}
	if err := validateCommand(run.Command); err != nil {
		return store.Deployment{}, err
	}
	// A declared value is passed to the unit as a systemd-run --setenv entry.
	// Refuse one systemd could not carry here, before a build, rather than
	// leaving a unit that fails to load.
	if err := units.ValidateEnv(run.Env); err != nil {
		return store.Deployment{}, fmt.Errorf("%w: %v", ErrInvalidEnv, err)
	}

	// Resolve the branch before the name: on the default branch the name is the
	// project alone, so we must know whether the requested branch is the default.
	// Resolution is remote-only: a URL-only Remote ls-remotes the ref, and
	// nothing about this project is written under the state directory.
	remote := git.Remote{URL: project.URL}
	defaultBranch, err := remote.DefaultBranch(ctx)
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
			name = naming.NodeName(project.Name, "")
		} else {
			name = naming.NodeName(project.Name, branch)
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

	resolved, err := remote.Resolve(ctx, branch)
	if err != nil {
		return store.Deployment{}, err
	}
	commit := resolved.SHA

	// Every deployment reserves the host's fixed port block; the size is not a
	// request field.
	block, err := s.ports.Block(name, s.cfg.PortBlockSize())
	if err != nil {
		return store.Deployment{}, err
	}

	now := s.now()
	ephemeral, temporary, ttlDays, expiresAt, err := resolveLifecycle(project, req, now)
	if err != nil {
		return store.Deployment{}, err
	}

	rec := store.Deployment{
		Name:      name,
		Project:   project.Name,
		RepoURL:   project.URL,
		Ref:       branch,
		Commit:    commit,
		State:     store.StateBuilding,
		Build:     build,
		Run:       run,
		Ephemeral: ephemeral,
		Temporary: temporary,
		TTLDays:   ttlDays,
		ExpiresAt: expiresAt,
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

// resolveLifecycle layers a request's lifecycle over the project's over the
// constants: ephemeral defaults true, temporary defaults false, and a temporary
// deployment's ttl_days defaults to DefaultTTLDays. The request's zero values
// mean "not set", so the project's declared lifetime applies unless the request
// names one — which is how a project defines a temporary-preview default without
// every create repeating it. A negative ttl_days at either layer is refused, and
// the absolute deadline is computed once, here, so every later reader (the poll
// loop's reaper, the UI) sees the same expiry and a resume renews from the
// recorded ttl_days.
func resolveLifecycle(project projects.Project, req Request, now time.Time) (ephemeral, temporary bool, ttlDays int, expiresAt time.Time, err error) {
	ephemeral = true
	if project.Ephemeral != nil {
		ephemeral = *project.Ephemeral
	}
	if req.Ephemeral != nil {
		ephemeral = *req.Ephemeral
	}

	if project.Temporary != nil {
		temporary = *project.Temporary
	}
	if req.Temporary != nil {
		temporary = *req.Temporary
	}

	if !temporary {
		return ephemeral, false, 0, time.Time{}, nil
	}

	ttlDays = project.TTLDays
	if req.TTLDays != 0 {
		ttlDays = req.TTLDays
	}
	if ttlDays < 0 {
		return false, false, 0, time.Time{}, fmt.Errorf("%w: %d", ErrInvalidTTL, ttlDays)
	}
	if ttlDays == 0 {
		ttlDays = DefaultTTLDays
	}
	return ephemeral, true, ttlDays, now.AddDate(0, 0, ttlDays), nil
}

// ValidateRun checks the run block a project entry in projects.json declares,
// with the same rules a create applies to the effective scripts: the command
// must be present, its first argument must not be a relative path, and an env
// entry systemd cannot carry is refused. It lets the API refuse a project that
// could never produce a runnable deployment when the entry is written, instead
// of making every create for it a 422. There is no host default, so a nil run or
// an empty command is refused.
func ValidateRun(run *spec.Run) error {
	if run == nil || len(run.Command) == 0 {
		return fmt.Errorf("%w: a project must declare run.command; there is no host default", ErrNoCommand)
	}
	if err := validateCommand(run.Command); err != nil {
		return err
	}
	if err := units.ValidateEnv(run.Env); err != nil {
		return fmt.Errorf("%w: %v", ErrInvalidEnv, err)
	}
	return nil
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
// reserved name "ui" (the daemon's own node unit). It wraps the shared
// naming.ValidateName so the create path and the orchestrator agree.
func validateName(name string) error {
	if err := naming.ValidateName(name); err != nil {
		return fmt.Errorf("%w: %v", ErrInvalidName, err)
	}
	return nil
}

// trimRef strips a fully qualified refs/heads/ prefix so a branch named either
// way compares equal to the default branch.
func trimRef(ref string) string {
	return strings.TrimPrefix(strings.TrimSpace(ref), "refs/heads/")
}
