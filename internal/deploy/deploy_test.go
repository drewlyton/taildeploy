package deploy

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/drewlyton/taildeploy/internal/config"
	"github.com/drewlyton/taildeploy/internal/git"
	"github.com/drewlyton/taildeploy/internal/ports"
	"github.com/drewlyton/taildeploy/internal/projects"
	"github.com/drewlyton/taildeploy/internal/spec"
	"github.com/drewlyton/taildeploy/internal/store"
)

var fixedTime = time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)

// --- git fixture (real temporary repository, as internal/git's tests do) ----

func gitAvailable(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not on PATH")
	}
}

func runGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return strings.TrimSpace(string(out))
}

// newSourceRepo creates a real source project with one commit on "main" and
// returns its path. "main" is the default branch.
func newSourceRepo(t *testing.T) string {
	t.Helper()
	project := filepath.Join(t.TempDir(), "src")
	if err := os.MkdirAll(project, 0o755); err != nil {
		t.Fatal(err)
	}
	runGit(t, project, "init", "-q")
	runGit(t, project, "config", "user.email", "test@example.invalid")
	runGit(t, project, "config", "user.name", "test")
	if err := os.WriteFile(filepath.Join(project, "app.txt"), []byte("hello\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(t, project, "add", "app.txt")
	runGit(t, project, "commit", "-q", "-m", "one")
	runGit(t, project, "branch", "-M", "main")
	return project
}

// --- service fixture -------------------------------------------------------

type svcTest struct {
	svc *Service
	st  *store.Store
	pa  *ports.Allocator
	cfg *config.Config
}

func newService(t *testing.T, projectList []projects.Project) *svcTest {
	t.Helper()
	stateDir := t.TempDir()
	cfg := &config.Config{StateDir: stateDir, Tag: "tag:preview"}
	rs, err := projects.Open(stateDir)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range projectList {
		if err := rs.Add(r); err != nil {
			t.Fatal(err)
		}
	}
	st, err := store.Open(filepath.Join(stateDir, "deployments"))
	if err != nil {
		t.Fatal(err)
	}
	pa, err := ports.Open(stateDir)
	if err != nil {
		t.Fatal(err)
	}
	return &svcTest{svc: New(cfg, rs, st, pa, func() time.Time { return fixedTime }), st: st, pa: pa, cfg: cfg}
}

// processProject is a project whose overrides are the fallback a request overrides in
// turn.
func processProject(url string) projects.Project {
	return projects.Project{
		Name: "app",
		URL:  url,
		Run:  &spec.Run{Command: []string{"config-run"}, Ports: 1},
	}
}

// --- tests -----------------------------------------------------------------

func TestCreateDerivesNameOnDefaultBranch(t *testing.T) {
	gitAvailable(t)
	ctx := context.Background()
	tc := newService(t, []projects.Project{processProject(newSourceRepo(t))})

	rec, err := tc.svc.Create(ctx, Request{Project: "app"})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}

	if rec.Name != "app" {
		t.Errorf("Name = %q, want %q (project alone on the default branch)", rec.Name, "app")
	}
	if rec.Project != "app" || rec.Ref != "main" {
		t.Errorf("project/ref = %q/%q, want app/main", rec.Project, rec.Ref)
	}
	if rec.RepoURL == "" {
		t.Error("RepoURL empty; the record must carry the clone URL for a later redeploy")
	}
	if rec.State != store.StateBuilding {
		t.Errorf("State = %q, want building", rec.State)
	}
	if !rec.Ephemeral {
		t.Error("Ephemeral = false, want the default true")
	}
	if !rec.Tracked {
		t.Error("Tracked = false, want true (the branch is always set)")
	}
	if len(rec.Ports) != 1 {
		t.Errorf("Ports = %v, want one pre-allocated port", rec.Ports)
	}
	if rec.Commit == "" {
		t.Error("Commit empty; the branch must be resolved synchronously")
	}
	if rec.CreatedAt != fixedTime || rec.UpdatedAt != fixedTime {
		t.Errorf("timestamps = %v/%v, want the injected clock", rec.CreatedAt, rec.UpdatedAt)
	}

	// The record is persisted, exactly as returned.
	got, err := tc.st.Get("app")
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if !reflect.DeepEqual(got, rec) {
		t.Errorf("persisted record = %+v, want %+v", got, rec)
	}
}

func TestCreateCustomBranchName(t *testing.T) {
	gitAvailable(t)
	ctx := context.Background()
	repoURL := newSourceRepo(t)
	runGit(t, repoURL, "branch", "feature/x")
	tc := newService(t, []projects.Project{processProject(repoURL)})

	rec, err := tc.svc.Create(ctx, Request{Project: "app", Branch: "feature/x"})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if rec.Name != "app-feature-x" {
		t.Errorf("Name = %q, want %q", rec.Name, "app-feature-x")
	}
	if rec.Ref != "feature/x" {
		t.Errorf("Ref = %q, want feature/x", rec.Ref)
	}
}

// TestCreateExplicitDefaultBranchIsStillTheProjectName pins that naming asks what
// the default branch IS, not whether a branch was given: a request that names
// the default branch explicitly still deploys as the project.
func TestCreateExplicitDefaultBranchIsStillTheProjectName(t *testing.T) {
	gitAvailable(t)
	ctx := context.Background()
	tc := newService(t, []projects.Project{processProject(newSourceRepo(t))})

	rec, err := tc.svc.Create(ctx, Request{Project: "app", Branch: "main"})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if rec.Name != "app" {
		t.Errorf("Name = %q, want %q for an explicit default branch", rec.Name, "app")
	}
}

func TestCreateRequestOverridesFallback(t *testing.T) {
	gitAvailable(t)
	ctx := context.Background()
	tc := newService(t, []projects.Project{processProject(newSourceRepo(t))})

	rec, err := tc.svc.Create(ctx, Request{
		Project: "app",
		Build:   spec.Build{Command: []string{"req-build"}},
		Run:     spec.Run{Command: []string{"req-run"}, Ports: 2, Health: "/ready"},
	})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if !reflect.DeepEqual(rec.Build.Command, []string{"req-build"}) {
		t.Errorf("Build.Command = %v, want the request's", rec.Build.Command)
	}
	if !reflect.DeepEqual(rec.Run.Command, []string{"req-run"}) {
		t.Errorf("Run.Command = %v, want the request's", rec.Run.Command)
	}
	if rec.Run.Ports != 2 || rec.Run.Health != "/ready" {
		t.Errorf("Run = %+v, want ports 2 health /ready", rec.Run)
	}
	if len(rec.Ports) != 2 {
		t.Errorf("Ports = %v, want a 2-port block", rec.Ports)
	}
}

func TestCreateOmittedFieldsFallBackToProject(t *testing.T) {
	gitAvailable(t)
	ctx := context.Background()
	repoURL := newSourceRepo(t)
	project := processProject(repoURL)
	project.Build = &spec.Build{Command: []string{"config-build"}}
	tc := newService(t, []projects.Project{project})

	rec, err := tc.svc.Create(ctx, Request{Project: "app"})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if !reflect.DeepEqual(rec.Build.Command, []string{"config-build"}) {
		t.Errorf("Build.Command = %v, want the project's fallback", rec.Build.Command)
	}
	if !reflect.DeepEqual(rec.Run.Command, []string{"config-run"}) {
		t.Errorf("Run.Command = %v, want the project's fallback", rec.Run.Command)
	}
}

func TestCreateEphemeral(t *testing.T) {
	gitAvailable(t)
	ctx := context.Background()

	t.Run("explicit false", func(t *testing.T) {
		tc := newService(t, []projects.Project{processProject(newSourceRepo(t))})
		f := false
		rec, err := tc.svc.Create(ctx, Request{Project: "app", Ephemeral: &f})
		if err != nil {
			t.Fatalf("Create: %v", err)
		}
		if rec.Ephemeral {
			t.Error("Ephemeral = true, want the requested false")
		}
	})

	t.Run("explicit true", func(t *testing.T) {
		tc := newService(t, []projects.Project{processProject(newSourceRepo(t))})
		tr := true
		rec, err := tc.svc.Create(ctx, Request{Project: "app", Ephemeral: &tr})
		if err != nil {
			t.Fatalf("Create: %v", err)
		}
		if !rec.Ephemeral {
			t.Error("Ephemeral = false, want the requested true")
		}
	})
}

func TestCreateNameOverride(t *testing.T) {
	gitAvailable(t)
	ctx := context.Background()
	tc := newService(t, []projects.Project{processProject(newSourceRepo(t))})

	rec, err := tc.svc.Create(ctx, Request{Project: "app", Name: "custom"})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if rec.Name != "custom" {
		t.Errorf("Name = %q, want custom", rec.Name)
	}
}

func TestCreateErrors(t *testing.T) {
	gitAvailable(t)
	ctx := context.Background()

	repoURL := newSourceRepo(t)
	process := processProject(repoURL)
	blank := projects.Project{Name: "blank", URL: repoURL}

	tests := []struct {
		name     string
		projects []projects.Project
		seed     string
		req      Request
		wantErr  error
	}{
		{"missing project", []projects.Project{process}, "", Request{}, ErrProjectRequired},
		{"unknown project", []projects.Project{process}, "", Request{Project: "nope"}, ErrUnknownProject},
		{"name in use", []projects.Project{process}, "app", Request{Project: "app"}, ErrNameInUse},
		{"no run command", []projects.Project{blank}, "", Request{Project: "blank"}, ErrNoCommand},
		{"relative first argument", []projects.Project{process}, "", Request{Project: "app", Run: spec.Run{Command: []string{"../devcontrol"}, Ports: 1}}, ErrRelativeCommand},
		{"illegal env key", []projects.Project{process}, "", Request{Project: "app", Run: spec.Run{Command: []string{"run"}, Ports: 1, Env: map[string]string{"1bad": "x"}}}, ErrInvalidEnv},
		{"reserved name", []projects.Project{process}, "", Request{Project: "app", Name: "ui"}, ErrInvalidName},
		{"unclean name", []projects.Project{process}, "", Request{Project: "app", Name: "Bad Name"}, ErrInvalidName},
		{"unknown branch", []projects.Project{process}, "", Request{Project: "app", Branch: "does-not-exist"}, git.ErrNoRef},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			s := newService(t, tc.projects)
			if tc.seed != "" {
				if err := s.st.Put(store.Deployment{Name: tc.seed, State: store.StateLive}); err != nil {
					t.Fatal(err)
				}
			}
			_, err := s.svc.Create(ctx, tc.req)
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("Create err = %v, want %v", err, tc.wantErr)
			}
			// A rejected request must not leave a record.
			if tc.seed == "" {
				if _, gerr := s.st.Get("app"); !errors.Is(gerr, store.ErrNotFound) {
					t.Errorf("record written for a rejected request: %v", gerr)
				}
			}
		})
	}
}

// TestValidateCommand pins the relative-first-token rule. systemd resolves
// ExecStart's first token as an absolute path or a bare name on PATH and never
// against WorkingDirectory, so a relative path (which contains a slash but is
// not absolute) is refused while a bare name and an absolute path stay legal.
// A ${PLACEHOLDER}-led token is left to expansion: the placeholders that name a
// directory expand to absolute paths.
func TestValidateCommand(t *testing.T) {
	for _, tc := range []struct {
		name    string
		argv    []string
		wantErr bool
	}{
		{"bare name is on PATH", []string{"go", "build"}, false},
		{"bare name with no slash", []string{"node"}, false},
		{"absolute path", []string{"/usr/bin/node", "x"}, false},
		{"dot-relative is refused", []string{"./app"}, true},
		{"dot-dot-relative is refused", []string{"../devcontrol"}, true},
		{"subdirectory-relative is refused", []string{"sub/app"}, true},
		{"empty argv is not this check's business", nil, false},
		{"release placeholder is left to expansion", []string{"${RELEASE}/devcontrol"}, false},
		{"source placeholder is left to expansion", []string{"${SRC}/run.sh"}, false},
		{"data placeholder is left to expansion", []string{"${DATA}/bin/app"}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := validateCommand(tc.argv)
			if tc.wantErr {
				if !errors.Is(err, ErrRelativeCommand) {
					t.Fatalf("validateCommand(%v) = %v, want ErrRelativeCommand", tc.argv, err)
				}
				return
			}
			if err != nil {
				t.Fatalf("validateCommand(%v) = %v, want nil", tc.argv, err)
			}
		})
	}
}

// TestValidateRunOverrides pins the project-write check: a project that declares no
// run block, or an empty command, is valid because it inherits the host
// default, while a declared relative command or an env entry systemd cannot
// carry is refused with the same sentinel a create uses. It is what lets the
// API reject an unrunnable project when it is written rather than at every create.
func TestValidateRunOverrides(t *testing.T) {
	for _, tc := range []struct {
		name    string
		run     *spec.Run
		wantErr error
	}{
		{"nil override inherits the default", nil, nil},
		{"empty override inherits the default", &spec.Run{}, nil},
		{"a valid command", &spec.Run{Command: []string{"go", "run", "."}, Ports: 1}, nil},
		{"a release placeholder", &spec.Run{Command: []string{"${RELEASE}/app"}}, nil},
		{
			"relative command", &spec.Run{Command: []string{"../app"}},
			ErrRelativeCommand,
		},
		{
			"illegal env key", &spec.Run{Command: []string{"go"}, Env: map[string]string{"1BAD": "x"}},
			ErrInvalidEnv,
		},
		{
			"env value with a control character", &spec.Run{Env: map[string]string{"A": "x\x00y"}},
			ErrInvalidEnv,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := ValidateRunOverrides(tc.run)
			if tc.wantErr == nil {
				if err != nil {
					t.Fatalf("ValidateRunOverrides(%+v) = %v, want nil", tc.run, err)
				}
				return
			}
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("ValidateRunOverrides(%+v) = %v, want %v", tc.run, err, tc.wantErr)
			}
		})
	}
}

// TestCreateLayersEnv pins that declared env is merged key by key across the
// three layers — the request wins, then the project's projects.json run.env, then the
// host default — and is persisted in the record, so a redeploy reproduces it.
func TestCreateLayersEnv(t *testing.T) {
	gitAvailable(t)
	ctx := context.Background()

	project := projects.Project{
		Name: "app",
		URL:  newSourceRepo(t),
		Run: &spec.Run{
			Command: []string{"config-run"},
			Env:     map[string]string{"A": "project", "B": "project"},
		},
	}
	tc := newService(t, []projects.Project{project})
	tc.cfg.Defaults.Run = spec.Run{Ports: 1, Env: map[string]string{"A": "host", "C": "host"}}

	rec, err := tc.svc.Create(ctx, Request{Project: "app", Run: spec.Run{Env: map[string]string{"B": "req"}}})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	want := map[string]string{"A": "project", "B": "req", "C": "host"}
	if !reflect.DeepEqual(rec.Run.Env, want) {
		t.Errorf("Run.Env = %v, want %v", rec.Run.Env, want)
	}

	stored, err := tc.st.Get(rec.Name)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(stored.Run.Env, want) {
		t.Errorf("stored Run.Env = %v, want %v", stored.Run.Env, want)
	}
}

// TestCreateRejectsOccupiedNameWithoutTouchingPorts pins that the in-use check
// happens before the port block is allocated: a rejected create cannot leak a
// block.
func TestCreateRejectsOccupiedNameWithoutTouchingPorts(t *testing.T) {
	gitAvailable(t)
	ctx := context.Background()
	tc := newService(t, []projects.Project{processProject(newSourceRepo(t))})

	if err := tc.st.Put(store.Deployment{Name: "app", State: store.StateLive}); err != nil {
		t.Fatal(err)
	}
	if _, err := tc.svc.Create(ctx, Request{Project: "app"}); !errors.Is(err, ErrNameInUse) {
		t.Fatalf("Create err = %v, want ErrNameInUse", err)
	}
	if got := tc.pa.Snapshot(); len(got) != 0 {
		t.Errorf("ports allocated for a rejected create: %v", got)
	}
}

// TestCreateLayersHostDefaultsProjectOverridesAndRequest pins the three-layer
// resolution: the request wins, then the project's projects.json overrides, then the
// host [defaults.*].
func TestCreateLayersHostDefaultsProjectOverridesAndRequest(t *testing.T) {
	gitAvailable(t)
	ctx := context.Background()

	repoURL := newSourceRepo(t)
	project := projects.Project{
		Name: "app",
		URL:  repoURL,
		// Overrides the host default build and run command; inherits the
		// host default port count because it sets none.
		Build: &spec.Build{Command: []string{"project-build"}},
		Run:   &spec.Run{Command: []string{"project-run"}},
	}
	tc := newService(t, []projects.Project{project})
	tc.cfg.Defaults.Build = spec.Build{Command: []string{"host-build"}}
	tc.cfg.Defaults.Run = spec.Run{Ports: 2}

	rec, err := tc.svc.Create(ctx, Request{Project: "app"})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if !reflect.DeepEqual(rec.Build.Command, []string{"project-build"}) {
		t.Errorf("Build.Command = %v, want the project's override", rec.Build.Command)
	}
	if !reflect.DeepEqual(rec.Run.Command, []string{"project-run"}) {
		t.Errorf("Run.Command = %v, want the project's override", rec.Run.Command)
	}
	if rec.Run.Ports != 2 {
		t.Errorf("Run.Ports = %d, want the host default 2", rec.Run.Ports)
	}

	rec, err = tc.svc.Create(ctx, Request{
		Project: "app",
		Name:    "req",
		Run:     spec.Run{Command: []string{"req-run"}, Ports: 1},
	})
	if err != nil {
		t.Fatalf("Create(request override): %v", err)
	}
	if !reflect.DeepEqual(rec.Build.Command, []string{"project-build"}) {
		t.Errorf("Build.Command = %v, want the project's override (request did not set one)", rec.Build.Command)
	}
	if !reflect.DeepEqual(rec.Run.Command, []string{"req-run"}) {
		t.Errorf("Run.Command = %v, want the request's override", rec.Run.Command)
	}
}
