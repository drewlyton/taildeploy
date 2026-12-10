package reconcile

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/drewlyton/taildeploy/internal/build"
	"github.com/drewlyton/taildeploy/internal/config"
	"github.com/drewlyton/taildeploy/internal/nodes"
	"github.com/drewlyton/taildeploy/internal/ports"
	"github.com/drewlyton/taildeploy/internal/projects"
	"github.com/drewlyton/taildeploy/internal/spec"
	"github.com/drewlyton/taildeploy/internal/store"
	"github.com/drewlyton/taildeploy/internal/units"
)

// --- fakes -----------------------------------------------------------------

// fakeNodes is the nodes.Manager seam. It scripts the URL (and tags) that Up
// returns and records how often Up was asked to run, so tests can assert the
// URL was reused rather than recomputed.
type fakeNodes struct {
	upCalls   int
	downCalls int
	urls      []string // successive URLs handed back by Up; empty means derive
	tags      []string
	upErr     error
	active    bool
	specsSeen []nodes.Spec

	// upReached, when non-nil, is signalled once Up has been entered, and
	// upBlock, when non-nil, is waited on before Up returns — together they let
	// a test hold an Up in flight while something else races it.
	upReached chan struct{}
	upBlock   chan struct{}
}

var _ nodes.Manager = (*fakeNodes)(nil)

func (f *fakeNodes) Up(ctx context.Context, s nodes.Spec) (nodes.Ready, error) {
	f.upCalls++
	f.specsSeen = append(f.specsSeen, s)
	if f.upReached != nil {
		f.upReached <- struct{}{}
	}
	if f.upBlock != nil {
		select {
		case <-f.upBlock:
		case <-ctx.Done():
			return nodes.Ready{}, ctx.Err()
		}
	}
	if f.upErr != nil {
		return nodes.Ready{}, f.upErr
	}
	url := ""
	if len(f.urls) > 0 {
		url = f.urls[0]
		f.urls = f.urls[1:]
	}
	if url == "" {
		url = "https://" + s.Name + ".example.ts.net"
	}
	f.active = true
	return nodes.Ready{URL: url, Tags: f.tags}, nil
}

func (f *fakeNodes) Down(ctx context.Context, s nodes.Spec) error {
	f.downCalls++
	f.active = false
	return nil
}

func (f *fakeNodes) Active(ctx context.Context, s nodes.Spec) (bool, error) {
	return f.active, nil
}

// Tags returns the same tags Up was scripted to report, so a test that reuses
// an active node sees the applied tags a running node would.
func (f *fakeNodes) Tags(ctx context.Context, s nodes.Spec) ([]string, error) {
	return f.tags, nil
}

// fakeUnits is the units.Manager seam. RunApp starts a real loopback listener
// on PORT0 so the (real) units.Probe has something to connect to, which is how
// the readiness step is exercised without systemd.
type fakeUnits struct {
	runNodeCalled bool
	runAppCalls   []units.AppSpec
	runAppErr     error
	stopped       []string
	restarted     []string
	restartErr    error
	listeners     map[string]net.Listener

	// activeUnits are the units Active reports as active. RunApp and Stop
	// maintain the application unit's entry so recovery sees what systemd
	// would; a test can seed entries directly to model a unit that survived a
	// daemon restart.
	activeUnits map[string]bool

	// exitOnRunApp models an application that exits the moment it starts: RunApp
	// leaves its unit not-active and opens no port, exactly what a --collect
	// transient unit looks like once its process has failed. noListen keeps the
	// unit active but opens no port, modelling an application that runs yet
	// never answers. journalByUnit is what JournalUnit returns, the stopped
	// unit's last words.
	exitOnRunApp   bool
	noListen       bool
	journalByUnit  []string
	journalUnitErr error

	// extraPorts are listening ports Listeners reports for a unit on top of the
	// real loopback listener RunApp opened, so a test can model an application
	// that also binds a port of its own. listenersErr scripts an enumeration
	// failure, which the port-block check must treat as "nothing to assert".
	extraPorts   map[string][]int
	listenersErr error
}

var _ units.Manager = (*fakeUnits)(nil)

func newFakeUnits() *fakeUnits {
	return &fakeUnits{
		listeners:   map[string]net.Listener{},
		activeUnits: map[string]bool{},
		extraPorts:  map[string][]int{},
	}
}

func (f *fakeUnits) RunNode(ctx context.Context, s units.NodeSpec) error {
	f.runNodeCalled = true
	return nil
}

func (f *fakeUnits) RunApp(ctx context.Context, s units.AppSpec) error {
	f.runAppCalls = append(f.runAppCalls, s)
	if f.runAppErr != nil {
		return f.runAppErr
	}
	unit := s.UnitName()
	if f.exitOnRunApp {
		// The process exited at once: the unit is gone and nothing listens.
		f.activeUnits[unit] = false
		return nil
	}
	f.activeUnits[unit] = true
	if ln, ok := f.listeners[unit]; ok {
		_ = ln.Close()
		delete(f.listeners, unit)
	}
	port := s.Env["PORT0"]
	if port == "" || f.noListen {
		return nil
	}
	ln, err := net.Listen("tcp", "127.0.0.1:"+port)
	if err != nil {
		return err
	}
	f.listeners[unit] = ln
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			_ = c.Close()
		}
	}()
	return nil
}

func (f *fakeUnits) Stop(ctx context.Context, unit string) error {
	f.stopped = append(f.stopped, unit)
	delete(f.activeUnits, unit)
	if ln, ok := f.listeners[unit]; ok {
		_ = ln.Close()
		delete(f.listeners, unit)
	}
	return nil
}

func (f *fakeUnits) Restart(ctx context.Context, unit string) error {
	f.restarted = append(f.restarted, unit)
	return f.restartErr
}

func (f *fakeUnits) Follow(ctx context.Context, unit string, tail int, sink func(string) error) error {
	return nil
}

func (f *fakeUnits) Active(ctx context.Context, unit string) (bool, error) {
	return f.activeUnits[unit], nil
}
func (f *fakeUnits) Journal(ctx context.Context, unit string, lines int) ([]string, error) {
	return nil, nil
}
func (f *fakeUnits) JournalUnit(ctx context.Context, unit string, lines int) ([]string, error) {
	return f.journalByUnit, f.journalUnitErr
}

// Listeners reports the ports the unit's real listener holds, plus any a test
// declared in extraPorts, so the port-block check runs against a realistic
// enumeration without systemd.
func (f *fakeUnits) Listeners(ctx context.Context, unit string) ([]int, error) {
	if f.listenersErr != nil {
		return nil, f.listenersErr
	}
	var ports []int
	if ln, ok := f.listeners[unit]; ok {
		if ta, ok := ln.Addr().(*net.TCPAddr); ok {
			ports = append(ports, ta.Port)
		}
	}
	ports = append(ports, f.extraPorts[unit]...)
	sort.Ints(ports)
	return ports, nil
}

func (f *fakeUnits) closeAll() {
	for _, ln := range f.listeners {
		_ = ln.Close()
	}
	f.listeners = map[string]net.Listener{}
}

// --- git helper (real temporary repository, as internal/git's tests do) -----

func gitAvailable(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not on PATH")
	}
	if _, err := exec.LookPath("tar"); err != nil {
		t.Skip("tar not on PATH")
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

// newSourceRepo creates a real source repository with one commit on branch
// "main" and returns its path.
func newSourceRepo(t *testing.T, parent string) string {
	t.Helper()
	project := filepath.Join(parent, "src")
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

// --- orchestrator helper ---------------------------------------------------

func newTestOrchestrator(t *testing.T, cfg *config.Config, u *fakeUnits, n *fakeNodes, projectList ...projects.Project) (*Orchestrator, *store.Store, *ports.Allocator) {
	t.Helper()
	return newTestOrchestratorOpts(t, cfg, u, n, projectList, nil)
}

// newTestOrchestratorOpts is newTestOrchestrator with the projects.json entries to
// seed and a hook to adjust Options (for example to wire OnTransition) before
// New runs.
func newTestOrchestratorOpts(t *testing.T, cfg *config.Config, u *fakeUnits, n *fakeNodes, projectList []projects.Project, mutate func(*Options)) (*Orchestrator, *store.Store, *ports.Allocator) {
	t.Helper()
	st, err := store.Open(filepath.Join(cfg.StateDir, "deployments"))
	if err != nil {
		t.Fatal(err)
	}
	pa, err := ports.Open(cfg.StateDir)
	if err != nil {
		t.Fatal(err)
	}
	rs, err := projects.Open(cfg.StateDir)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range projectList {
		if err := rs.Add(r); err != nil {
			t.Fatal(err)
		}
	}
	opts := Options{Config: cfg, Store: st, Ports: pa, Projects: rs, Units: u, Nodes: n}
	if mutate != nil {
		mutate(&opts)
	}
	return New(opts), st, pa
}

func processProject(url string) projects.Project {
	return projects.Project{
		Name: "app",
		URL:  url,
		Run: &spec.Run{
			Command: []string{"true"},
		},
	}
}

// --- tests -----------------------------------------------------------------

// TestUpConcurrentDownIsNotReversed pins docs/07 invariant 2: a down that lands
// while an up is in flight is authoritative, and the up must not resurrect the
// deployment by force-writing past the terminal state.
func TestUpConcurrentDownIsNotReversed(t *testing.T) {
	gitAvailable(t)
	ctx := context.Background()

	stateDir := t.TempDir()
	repoURL := newSourceRepo(t, t.TempDir())
	cfg := &config.Config{StateDir: stateDir}
	u := newFakeUnits()
	defer u.closeAll()
	n := &fakeNodes{
		active:    false, // force Up down the node path, so it stops inside Up
		upReached: make(chan struct{}, 1),
		upBlock:   make(chan struct{}),
	}
	o, st, _ := newTestOrchestrator(t, cfg, u, n, processProject(repoURL))

	// A live deployment, as a redeploy would find.
	live := store.Deployment{
		Name: "app-main", Project: "app", Ref: "main",
		State: store.StateLive, URL: "https://app-main.example.ts.net",
		Ports: []int{32100}, CreatedAt: time.Now(), UpdatedAt: time.Now(),
	}
	if err := st.Put(live); err != nil {
		t.Fatal(err)
	}

	done := make(chan error, 1)
	go func() {
		_, err := o.Up(ctx, "app", "main", "")
		done <- err
	}()

	<-n.upReached // Up is inside nodes.Up, before its "starting" write
	if err := o.Down(ctx, "app-main"); err != nil {
		t.Fatalf("Down during Up: %v", err)
	}
	close(n.upBlock) // let Up continue into its state write

	if err := <-done; err == nil {
		t.Fatal("Up succeeded, want it to lose to the concurrent down")
	}

	rec, err := st.Get("app-main")
	if err != nil {
		t.Fatal(err)
	}
	if rec.State != store.StateStopped {
		t.Fatalf("state = %q, want %q: a concurrent down must not be reversed", rec.State, store.StateStopped)
	}
	if len(u.runAppCalls) != 0 {
		t.Errorf("RunApp called %d times, want 0", len(u.runAppCalls))
	}
}

// TestUpConcurrentDownNotRevivedWhenForceRetry pins the force=true half of
// invariant 2: an up that started against a TERMINAL (failed) record must still
// lose to a concurrent down. A failed→stopped transition is terminal-to-
// terminal and always allowed, so the step-7 force flag would silently revive
// it without the in-fn guard.
func TestUpConcurrentDownNotRevivedWhenForceRetry(t *testing.T) {
	gitAvailable(t)
	ctx := context.Background()

	stateDir := t.TempDir()
	repoURL := newSourceRepo(t, t.TempDir())
	cfg := &config.Config{StateDir: stateDir}
	u := newFakeUnits()
	defer u.closeAll()
	n := &fakeNodes{
		active:    false,
		upReached: make(chan struct{}, 1),
		upBlock:   make(chan struct{}),
	}
	o, st, _ := newTestOrchestrator(t, cfg, u, n, processProject(repoURL))

	// A terminal failed record — what a redeploy/retry starts from, and why
	// reconcile carries force=true into the step-7 write.
	failed := store.Deployment{
		Name: "app-main", Project: "app", Ref: "main",
		State: store.StateFailed, Error: "previous failure",
		URL: "https://app-main.example.ts.net", Ports: []int{32100},
		CreatedAt: time.Now(), UpdatedAt: time.Now(),
	}
	if err := st.Put(failed); err != nil {
		t.Fatal(err)
	}

	done := make(chan error, 1)
	go func() {
		_, err := o.Up(ctx, "app", "main", "")
		done <- err
	}()

	<-n.upReached // Up is inside nodes.Up, before its "starting" write
	if err := o.Down(ctx, "app-main"); err != nil {
		t.Fatalf("Down during Up: %v", err)
	}
	close(n.upBlock)

	err := <-done
	if !errors.Is(err, errConcurrentStop) {
		t.Fatalf("Up err = %v, want errConcurrentStop: the terminal-retry force must not revive a concurrent down", err)
	}

	rec, err := st.Get("app-main")
	if err != nil {
		t.Fatal(err)
	}
	if rec.State != store.StateStopped {
		t.Fatalf("state = %q, want %q: the concurrent down is authoritative", rec.State, store.StateStopped)
	}
	if len(u.runAppCalls) != 0 {
		t.Errorf("RunApp called %d times, want 0", len(u.runAppCalls))
	}
}

// TestUpDoesNotResurrectAfterDelete pins the other half of docs/07 invariant 2:
// an up whose record is deleted mid-flight (a concurrent DELETE) must not write
// a fresh failed record afterwards — a record that never existed is the only
// case a failed record may be created for.
func TestUpDoesNotResurrectAfterDelete(t *testing.T) {
	gitAvailable(t)
	ctx := context.Background()

	stateDir := t.TempDir()
	repoURL := newSourceRepo(t, t.TempDir())
	cfg := &config.Config{StateDir: stateDir}
	u := newFakeUnits()
	defer u.closeAll()
	n := &fakeNodes{
		active:    false,
		upReached: make(chan struct{}, 1),
		upBlock:   make(chan struct{}),
	}
	o, st, _ := newTestOrchestrator(t, cfg, u, n, processProject(repoURL))

	// The API writes building before dispatch, so up sees an existing record.
	seed := store.Deployment{
		Name: "app-main", Project: "app", Ref: "main",
		State: store.StateBuilding, URL: "https://app-main.example.ts.net",
		Ports: []int{32100}, CreatedAt: time.Now(), UpdatedAt: time.Now(),
	}
	if err := st.Put(seed); err != nil {
		t.Fatal(err)
	}

	done := make(chan error, 1)
	go func() {
		_, err := o.Up(ctx, "app", "main", "")
		done <- err
	}()

	<-n.upReached // inside nodes.Up; the record still exists here
	if err := o.Delete(ctx, "app-main"); err != nil {
		t.Fatalf("Delete during Up: %v", err)
	}
	close(n.upBlock)

	if err := <-done; err == nil {
		t.Fatal("Up succeeded, want it to lose to the concurrent delete")
	}

	if _, err := st.Get("app-main"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("record after the lost Up = %v, want ErrNotFound: a delete must not be resurrected", err)
	}
}

func TestUpDiscardsPartialCheckoutAndRebuilds(t *testing.T) {
	gitAvailable(t)
	ctx := context.Background()

	stateDir := t.TempDir()
	repoURL := newSourceRepo(t, t.TempDir())
	cfg := &config.Config{StateDir: stateDir}
	u := newFakeUnits()
	defer u.closeAll()
	n := &fakeNodes{urls: []string{"https://app-main.tail1234.ts.net"}}
	o, _, _ := newTestOrchestrator(t, cfg, u, n, processProject(repoURL))

	commit := runGit(t, repoURL, "rev-parse", "HEAD")
	// A build interrupted before the .built marker: src/ exists and is
	// non-empty. docs/07 invariant 4 says it is never reused; it must be
	// discarded and redone, which is exactly what recovery needs after a
	// mid-build crash.
	srcDir := filepath.Join(stateDir, "builds", "app", commit, "src")
	if err := os.MkdirAll(srcDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(srcDir, "partial.txt"), []byte("half\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	d, err := o.Up(ctx, "app", "main", "")
	if err != nil {
		t.Fatalf("Up over a partial checkout: %v (must discard it and redo, not fail)", err)
	}
	if d.State != store.StateLive {
		t.Fatalf("state = %q, want live", d.State)
	}
	if _, err := os.Stat(filepath.Join(srcDir, "partial.txt")); !os.IsNotExist(err) {
		t.Errorf("partial file survived the discard: stat err = %v", err)
	}
	if _, err := os.Stat(filepath.Join(srcDir, "app.txt")); err != nil {
		t.Errorf("fresh checkout missing app.txt: %v", err)
	}
}

// TestUpDoesNotReviveStoppedRecord pins the create-path half of docs/07
// invariant 2: Up is the entry creation dispatches after writing a `building`
// record, so a `stopped` record it finds can only be a concurrent stop, which
// wins. Removing the stopped-record guard in up's step-7 write makes it bring
// the stopped record back up and this test fails.
func TestUpDoesNotReviveStoppedRecord(t *testing.T) {
	gitAvailable(t)
	ctx := context.Background()

	stateDir := t.TempDir()
	repoURL := newSourceRepo(t, t.TempDir())
	cfg := &config.Config{StateDir: stateDir}
	u := newFakeUnits()
	defer u.closeAll()
	n := &fakeNodes{active: true}
	o, st, _ := newTestOrchestrator(t, cfg, u, n, processProject(repoURL))

	commit := runGit(t, repoURL, "rev-parse", "HEAD")
	seedRecord(t, st, trackedRecord("app-main", commit, store.StateStopped))

	if _, err := o.Up(ctx, "app", "main", "app-main"); !errors.Is(err, errConcurrentStop) {
		t.Fatalf("Up err = %v, want errConcurrentStop", err)
	}
	if len(u.runAppCalls) != 0 {
		t.Errorf("RunApp called %d times, want 0: a create path must not revive a stop", len(u.runAppCalls))
	}
	rec, err := st.Get("app-main")
	if err != nil {
		t.Fatal(err)
	}
	if rec.State != store.StateStopped {
		t.Errorf("state = %q, want stopped", rec.State)
	}
}

// TestUpBuildFailureLeavesRunningReleaseAlone pins docs/07 invariant 1 at the
// unit seam: a build failure over a live record must not stop the running
// release. Stopping the app before (or instead of) checking the build makes
// this fail.
func TestUpBuildFailureLeavesRunningReleaseAlone(t *testing.T) {
	gitAvailable(t)
	ctx := context.Background()

	stateDir := t.TempDir()
	repoURL := newSourceRepo(t, t.TempDir())
	cfg := &config.Config{StateDir: stateDir}
	u := newFakeUnits()
	defer u.closeAll()
	n := &fakeNodes{active: true}
	o, st, _ := newTestOrchestrator(t, cfg, u, n, processProject(repoURL))

	commit := runGit(t, repoURL, "rev-parse", "HEAD")
	rec := trackedRecord("app-main", commit, store.StateLive)
	rec.Build = spec.Build{Command: []string{"false"}} // the record's own build fails
	seedRecord(t, st, rec)
	u.activeUnits[appUnit("app-main")] = true // the running release is up

	if _, err := o.Up(ctx, "app", "main", "app-main"); err == nil {
		t.Fatal("Up succeeded, want the build to fail")
	}

	got, err := st.Get("app-main")
	if err != nil {
		t.Fatal(err)
	}
	if got.State != store.StateFailed {
		t.Errorf("state = %q, want failed", got.State)
	}
	if !u.activeUnits[appUnit("app-main")] {
		t.Error("the running release was taken down by a failed build (docs/07 invariant 1)")
	}
	if len(u.stopped) != 0 {
		t.Errorf("Stop called on %v, want none: build before swap", u.stopped)
	}
}

func TestUpBuildFailureLeavesFailedAndStartsNothing(t *testing.T) {
	gitAvailable(t)
	ctx := context.Background()

	stateDir := t.TempDir()
	repoURL := newSourceRepo(t, t.TempDir())
	project := processProject(repoURL)
	project.Build = &spec.Build{Command: []string{"false"}} // always fails

	cfg := &config.Config{StateDir: stateDir}
	u := newFakeUnits()
	defer u.closeAll()
	n := &fakeNodes{}
	o, st, _ := newTestOrchestrator(t, cfg, u, n, project)

	if _, err := o.Up(ctx, "app", "main", ""); err == nil {
		t.Fatal("Up succeeded, want build failure")
	}

	rec, err := st.Get("app-main")
	if err != nil {
		t.Fatalf("Get after failed build: %v", err)
	}
	if rec.State != store.StateFailed {
		t.Errorf("state = %q, want %q", rec.State, store.StateFailed)
	}
	if rec.Error == "" {
		t.Error("error field empty, want build error text")
	}
	if len(u.runAppCalls) != 0 {
		t.Errorf("RunApp called %d times, want 0", len(u.runAppCalls))
	}
	if n.upCalls != 0 {
		t.Errorf("nodes.Up called %d times, want 0", n.upCalls)
	}
	if build.Exists(filepath.Join(stateDir, "builds"), "app", rec.Commit) {
		t.Error(".built marker exists after a failed build")
	}
}

// TestUpShutdownDoesNotWriteFailed pins that a cancellation (the daemon
// shutting down) does not strand a deployment as failed. The build is killed
// mid-flight, which without the shutdown guard in markFailed writes failed with
// the new commit and leaves the poll permanently stalled on it. The record must
// be left as it was so recovery re-drives it.
func TestUpShutdownDoesNotWriteFailed(t *testing.T) {
	gitAvailable(t)

	stateDir := t.TempDir()
	repoURL := newSourceRepo(t, t.TempDir())
	cfg := &config.Config{StateDir: stateDir}
	u := newFakeUnits()
	defer u.closeAll()
	n := &fakeNodes{active: true}
	o, st, _ := newTestOrchestrator(t, cfg, u, n, processProject(repoURL))

	commit := runGit(t, repoURL, "rev-parse", "HEAD")
	rec := trackedRecord("app-main", commit, store.StateLive)
	rec.Build = spec.Build{Command: []string{"sh", "-c", "touch started && exec sleep 30"}}
	seedRecord(t, st, rec)

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		_, _ = o.Up(ctx, "app", "main", "app-main")
		close(done)
	}()

	// Wait for the build command to start, then cancel as a shutdown would.
	started := filepath.Join(stateDir, "builds", "app", commit, "src", "started")
	deadline := time.Now().Add(10 * time.Second)
	for {
		if _, err := os.Stat(started); err == nil {
			break
		}
		if time.Now().After(deadline) {
			cancel()
			t.Fatal("the build never started")
		}
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	<-done

	got, err := st.Get("app-main")
	if err != nil {
		t.Fatal(err)
	}
	if got.State == store.StateFailed {
		t.Fatalf("a shutdown during a build wrote failed; the record must be left for recovery")
	}
	if got.State != store.StateLive {
		t.Errorf("state = %q, want unchanged live", got.State)
	}
}

func TestUpNodeNeverReadyLeavesFailedAndStartsNoApp(t *testing.T) {
	gitAvailable(t)
	ctx := context.Background()

	stateDir := t.TempDir()
	repoURL := newSourceRepo(t, t.TempDir())
	cfg := &config.Config{StateDir: stateDir}
	u := newFakeUnits()
	defer u.closeAll()
	n := &fakeNodes{upErr: nodes.ErrNotReady}
	o, st, _ := newTestOrchestrator(t, cfg, u, n, processProject(repoURL))

	if _, err := o.Up(ctx, "app", "main", ""); !errors.Is(err, nodes.ErrNotReady) {
		t.Fatalf("Up err = %v, want ErrNotReady", err)
	}

	rec, err := st.Get("app-main")
	if err != nil {
		t.Fatalf("Get after node failure: %v", err)
	}
	if rec.State != store.StateFailed {
		t.Errorf("state = %q, want %q", rec.State, store.StateFailed)
	}
	if len(u.runAppCalls) != 0 {
		t.Errorf("RunApp called %d times, want 0 (no application unit on node failure)", len(u.runAppCalls))
	}
	if n.upCalls != 1 {
		t.Errorf("nodes.Up called %d times, want 1", n.upCalls)
	}
	if n.downCalls == 0 {
		t.Error("nodes.Down not called: the half-started node was left running")
	}
}

// TestUpAppExitsDuringStartupFailsFastWithJournalTail pins the incident fix:
// when the application unit stops during startup, Up stops waiting at once
// instead of probing out the timeout, and the recorded failure carries the
// application's journal tail — the cause — rather than the connection-refused
// symptom. The unit is started by a --collect transient systemd-run, so its
// InvocationID is gone by the time it is inspected; the tail must come from the
// by-unit read.
func TestUpAppExitsDuringStartupFailsFastWithJournalTail(t *testing.T) {
	gitAvailable(t)
	ctx := context.Background()

	stateDir := t.TempDir()
	repoURL := newSourceRepo(t, t.TempDir())
	cfg := &config.Config{StateDir: stateDir}
	u := newFakeUnits()
	defer u.closeAll()
	u.exitOnRunApp = true
	u.journalByUnit = []string{
		"Started taildeploy-app-main-app.service",
		"failed to create mock OIDC listener: listen tcp 127.0.0.1:31602: bind: address already in use",
		"taildeploy-app-main-app.service: Main process exited, code=exited, status=1/FAILURE",
	}
	n := &fakeNodes{}
	o, st, _ := newTestOrchestrator(t, cfg, u, n, processProject(repoURL))
	o.readinessTimeout = 5 * time.Second

	start := time.Now()
	_, err := o.Up(ctx, "app", "main", "")
	elapsed := time.Since(start)
	if err == nil {
		t.Fatal("Up succeeded, want failure when the app exits during startup")
	}
	if !strings.Contains(err.Error(), "exited during startup") {
		t.Fatalf("Up err = %v, want it to name the startup exit", err)
	}
	if strings.Contains(err.Error(), "not ready within") {
		t.Fatalf("Up err = %v, want the exit's cause, not the probe timeout", err)
	}
	if !strings.Contains(err.Error(), "address already in use") {
		t.Fatalf("Up err = %v, want the journal tail", err)
	}
	if !strings.Contains(err.Error(), "status=1/FAILURE") {
		t.Fatalf("Up err = %v, want the exit status from the journal", err)
	}
	if elapsed >= o.readinessTimeout {
		t.Fatalf("Up took %v, want it to fail fast rather than wait out %v", elapsed, o.readinessTimeout)
	}

	rec, gerr := st.Get("app-main")
	if gerr != nil {
		t.Fatalf("Get after failure: %v", gerr)
	}
	if rec.State != store.StateFailed {
		t.Errorf("state = %q, want %q", rec.State, store.StateFailed)
	}
	if !strings.Contains(rec.Error, "address already in use") {
		t.Errorf("recorded error = %q, want the journal tail in it", rec.Error)
	}
}

// TestUpAppStaysRunningButNeverListensTimesOut is the other half: a unit that
// stays active but never answers is still a timeout, and the message keeps
// today's shape rather than claiming the unit exited.
func TestUpAppStaysRunningButNeverListensTimesOut(t *testing.T) {
	gitAvailable(t)
	ctx := context.Background()

	stateDir := t.TempDir()
	repoURL := newSourceRepo(t, t.TempDir())
	cfg := &config.Config{StateDir: stateDir}
	u := newFakeUnits()
	defer u.closeAll()
	u.noListen = true
	n := &fakeNodes{}
	o, st, _ := newTestOrchestrator(t, cfg, u, n, processProject(repoURL))
	o.readinessTimeout = 200 * time.Millisecond

	_, err := o.Up(ctx, "app", "main", "")
	if err == nil {
		t.Fatal("Up succeeded, want a timeout")
	}
	if !strings.Contains(err.Error(), "not ready within") {
		t.Fatalf("Up err = %v, want the timeout message for a running unit that never listens", err)
	}
	if strings.Contains(err.Error(), "exited during startup") {
		t.Fatalf("Up err = %v, want no exit claim for a unit that is still active", err)
	}

	rec, gerr := st.Get("app-main")
	if gerr != nil {
		t.Fatalf("Get after failure: %v", gerr)
	}
	if rec.State != store.StateFailed {
		t.Errorf("state = %q, want %q", rec.State, store.StateFailed)
	}
}

// TestUpAppBecomesReady is the happy path: a listening unit goes live and no
// failure is recorded.
func TestUpAppBecomesReady(t *testing.T) {
	gitAvailable(t)
	ctx := context.Background()

	stateDir := t.TempDir()
	repoURL := newSourceRepo(t, t.TempDir())
	cfg := &config.Config{StateDir: stateDir}
	u := newFakeUnits()
	defer u.closeAll()
	n := &fakeNodes{}
	o, st, _ := newTestOrchestrator(t, cfg, u, n, processProject(repoURL))
	o.readinessTimeout = 2 * time.Second

	rec, err := o.Up(ctx, "app", "main", "")
	if err != nil {
		t.Fatalf("Up: %v", err)
	}
	if rec.State != store.StateLive {
		t.Errorf("state = %q, want %q", rec.State, store.StateLive)
	}
	stored, gerr := st.Get("app-main")
	if gerr != nil {
		t.Fatalf("Get: %v", gerr)
	}
	if stored.State != store.StateLive || stored.Error != "" {
		t.Errorf("stored = %+v, want live with no error", stored)
	}
}

// TestAssertListenersInBlock pins the port-block rule's boundaries. A socket
// inside the deployment's own block is fine. An OS-assigned ephemeral port
// outside the block is normal for many applications and must NOT fail the
// deployment — it is logged. Only two things fail: a socket inside another
// deployment's block (a real cross-deployment conflict) and a socket that is
// neither in this deployment's block nor in the kernel's ephemeral range (a
// hardcoded port nothing could have allocated).
func TestAssertListenersInBlock(t *testing.T) {
	// The deployment's own block is fixed and high, so it never overlaps the
	// allocator's MinPort-based allocation on a host where those ports are busy.
	own := []int{60000, 60001}
	eph := kernelEphemeralRange()
	// A port the OS could hand out, and one it never would.
	ephemeral := eph.Lo + (eph.Hi-eph.Lo)/2
	hardcoded := eph.Lo - 1

	tests := []struct {
		name string
		// specs select which ports the fake reports: the deployment's own, a
		// port in another deployment's block, an OS-assigned ephemeral port, or
		// a hardcoded one outside the ephemeral range.
		specs        []string
		listenersErr error
		wantErr      bool
		wantLog      bool
	}{
		{name: "inside the block", specs: []string{"own"}},
		{name: "ephemeral outside the block is allowed and logged", specs: []string{"own", "ephemeral"}, wantLog: true},
		{name: "no listeners at all"},
		{name: "a port in another deployment's block fails", specs: []string{"own", "other"}, wantErr: true},
		{name: "a hardcoded port outside the ephemeral range fails", specs: []string{"own", "hardcoded"}, wantErr: true},
		{name: "several offenders are all named", specs: []string{"own", "other", "hardcoded"}, wantErr: true},
		{name: "an enumeration failure is not a deployment failure", listenersErr: errors.New("systemctl exploded")},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			// A real port database, so the check reads the other deployment's
			// block from the same Snapshot the allocator writes.
			pa, err := ports.Open(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			other, err := pa.Block("other", 2)
			if err != nil {
				t.Fatal(err)
			}

			var listeners []int
			for _, spec := range tc.specs {
				switch spec {
				case "own":
					listeners = append(listeners, own[0])
				case "other":
					listeners = append(listeners, other[1])
				case "ephemeral":
					listeners = append(listeners, ephemeral)
				case "hardcoded":
					listeners = append(listeners, hardcoded)
				}
			}

			u := newFakeUnits()
			defer u.closeAll()
			u.extraPorts["taildeploy-own-app"] = listeners
			u.listenersErr = tc.listenersErr
			var logs []string
			o := &Orchestrator{units: u, ports: pa, logf: func(f string, a ...any) { logs = append(logs, fmt.Sprintf(f, a...)) }}

			err = o.assertListenersInBlock(context.Background(), "own", "taildeploy-own-app", own)
			if tc.wantErr {
				if err == nil {
					t.Fatal("assertListenersInBlock = nil, want a failure")
				}
				msg := err.Error()
				if !strings.Contains(msg, "taildeploy-own-app") || !strings.Contains(msg, portRange(own)) {
					t.Errorf("error %q must name the unit and the deployment's own block %s", msg, portRange(own))
				}
				for _, spec := range tc.specs {
					switch spec {
					case "other":
						if !strings.Contains(msg, fmt.Sprintf("%d", other[1])) || !strings.Contains(msg, portRange(other)) || !strings.Contains(msg, `deployment "other"`) {
							t.Errorf("error %q must name the other deployment's port %d and block %s", msg, other[1], portRange(other))
						}
					case "hardcoded":
						if !strings.Contains(msg, fmt.Sprintf("%d", hardcoded)) || !strings.Contains(msg, "outside the kernel's ephemeral range") {
							t.Errorf("error %q must name the hardcoded port %d and say why", msg, hardcoded)
						}
					}
				}
			} else if err != nil {
				t.Fatalf("assertListenersInBlock = %v, want nil", err)
			}

			joined := strings.Join(logs, "\n")
			if tc.wantLog && !strings.Contains(joined, fmt.Sprintf("%d", ephemeral)) {
				t.Errorf("log %q does not name the outside-block port %d", joined, ephemeral)
			}
			if tc.listenersErr != nil && !strings.Contains(joined, "could not read listening ports") {
				t.Errorf("log %q does not report the enumeration failure", joined)
			}
		})
	}
}

// TestParseEphemeralRange pins the kernel range parse and its fallbacks: the
// check is a safety net, so a missing or nonsensical file must never turn into
// a deployment failure.
func TestParseEphemeralRange(t *testing.T) {
	tests := []struct {
		in     string
		wantLo int
		wantHi int
	}{
		{"32768\t60999\n", 32768, 60999},
		{"1024 65535", 1024, 65535},
		{"", defaultEphemeralRange.Lo, defaultEphemeralRange.Hi},
		{"32768", defaultEphemeralRange.Lo, defaultEphemeralRange.Hi},
		{"not ports", defaultEphemeralRange.Lo, defaultEphemeralRange.Hi},
		{"60999 32768", defaultEphemeralRange.Lo, defaultEphemeralRange.Hi},
		{"0 65535", defaultEphemeralRange.Lo, defaultEphemeralRange.Hi},
		{"32768 70000", defaultEphemeralRange.Lo, defaultEphemeralRange.Hi},
	}
	for _, tc := range tests {
		got := parseEphemeralRange(tc.in)
		if got.Lo != tc.wantLo || got.Hi != tc.wantHi {
			t.Errorf("parseEphemeralRange(%q) = %s, want %d-%d", tc.in, got, tc.wantLo, tc.wantHi)
		}
	}
}

// TestUpFailsWhenListeningInAnotherDeploymentBlock is the wiring test: an
// application that answered on its block port but also holds another
// deployment's port is stopped and recorded failed, not left live.
func TestUpFailsWhenListeningInAnotherDeploymentBlock(t *testing.T) {
	gitAvailable(t)
	ctx := context.Background()

	stateDir := t.TempDir()
	repoURL := newSourceRepo(t, t.TempDir())
	cfg := &config.Config{StateDir: stateDir}
	u := newFakeUnits()
	defer u.closeAll()
	n := &fakeNodes{}
	o, st, pa := newTestOrchestrator(t, cfg, u, n, processProject(repoURL))
	o.readinessTimeout = 2 * time.Second

	// Another deployment already owns a port. The app's own block is allocated
	// after it, and the app also binds the other deployment's port.
	other, err := pa.Block("other", 1)
	if err != nil {
		t.Fatal(err)
	}
	u.extraPorts["taildeploy-app-main-app"] = []int{other[0]}

	_, err = o.Up(ctx, "app", "main", "")
	if err == nil {
		t.Fatal("Up succeeded, want failure for a socket in another deployment's block")
	}
	portText := fmt.Sprintf("listening on port %d", other[0])
	for _, want := range []string{portText, `deployment "other"`, portRange(other), "taildeploy-app-main-app"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q does not contain %q", err, want)
		}
	}

	rec, gerr := st.Get("app-main")
	if gerr != nil {
		t.Fatalf("Get after failure: %v", gerr)
	}
	if rec.State != store.StateFailed {
		t.Errorf("state = %q, want %q", rec.State, store.StateFailed)
	}
	if !strings.Contains(rec.Error, portText) {
		t.Errorf("recorded error = %q, want the offending socket named", rec.Error)
	}
	if !contains(u.stopped, "taildeploy-app-main-app") {
		t.Errorf("stopped = %v, want the application unit stopped", u.stopped)
	}
	if n.downCalls != 1 {
		t.Errorf("node down calls = %d, want 1 (the node this Up started is torn down)", n.downCalls)
	}
}

// TestUpAllowsEphemeralListenerOutsideBlock guards the revised rule: an
// application that also binds an OS-assigned ephemeral port is healthy and must
// go live, with the port logged rather than failing the deployment.
func TestUpAllowsEphemeralListenerOutsideBlock(t *testing.T) {
	gitAvailable(t)
	ctx := context.Background()

	stateDir := t.TempDir()
	repoURL := newSourceRepo(t, t.TempDir())
	cfg := &config.Config{StateDir: stateDir}
	u := newFakeUnits()
	defer u.closeAll()
	n := &fakeNodes{}
	var logs []string
	o, st, _ := newTestOrchestratorOpts(t, cfg, u, n, []projects.Project{processProject(repoURL)}, func(opts *Options) {
		opts.Logf = func(f string, a ...any) { logs = append(logs, fmt.Sprintf(f, a...)) }
	})
	o.readinessTimeout = 2 * time.Second
	u.extraPorts["taildeploy-app-main-app"] = []int{41530}

	rec, err := o.Up(ctx, "app", "main", "")
	if err != nil {
		t.Fatalf("Up: %v, want a healthy deployment with an ephemeral listener", err)
	}
	if rec.State != store.StateLive {
		t.Errorf("state = %q, want %q", rec.State, store.StateLive)
	}
	if stored, gerr := st.Get("app-main"); gerr != nil || stored.State != store.StateLive {
		t.Errorf("record = %+v, err = %v, want live", stored, gerr)
	}
	if joined := strings.Join(logs, "\n"); !strings.Contains(joined, "41530") {
		t.Errorf("log %q does not name the outside-block port", joined)
	}
}

func contains(hay []string, needle string) bool {
	for _, s := range hay {
		if s == needle {
			return true
		}
	}
	return false
}

func TestUpReusesPersistedURL(t *testing.T) {
	gitAvailable(t)
	ctx := context.Background()

	stateDir := t.TempDir()
	repoURL := newSourceRepo(t, t.TempDir())
	cfg := &config.Config{StateDir: stateDir}
	u := newFakeUnits()
	defer u.closeAll()
	first := "https://app-main.tail1234.ts.net"
	second := "https://app-main.tail5678.ts.net"
	n := &fakeNodes{urls: []string{first, second}, tags: []string{"tag:dev-preview"}}
	o, st, _ := newTestOrchestrator(t, cfg, u, n, processProject(repoURL))

	d1, err := o.Up(ctx, "app", "main", "")
	if err != nil {
		t.Fatalf("first Up: %v", err)
	}
	if d1.URL != first {
		t.Fatalf("first URL = %q, want %q", d1.URL, first)
	}
	if n.upCalls != 1 {
		t.Fatalf("nodes.Up called %d times after first Up, want 1", n.upCalls)
	}

	d2, err := o.Up(ctx, "app", "main", "")
	if err != nil {
		t.Fatalf("second Up: %v", err)
	}
	if d2.URL != first {
		t.Errorf("second URL = %q, want reused %q (not recomputed to %q)", d2.URL, first, second)
	}
	if n.upCalls != 1 {
		t.Errorf("nodes.Up called %d times after second Up, want still 1 (URL reused, not recomputed)", n.upCalls)
	}
	if len(u.runAppCalls) != 2 {
		t.Errorf("RunApp called %d times, want 2", len(u.runAppCalls))
	}
	// No tag is configured, so the record keeps the tag the node applied —
	// from Up on the first, and read back from the running node on the second.
	if d1.Tag != "tag:dev-preview" {
		t.Errorf("first Up tag = %q, want the node's applied tag", d1.Tag)
	}
	if d2.Tag != "tag:dev-preview" {
		t.Errorf("second Up tag = %q, want the reused node's applied tag", d2.Tag)
	}
	// A reused release keeps the build time recorded when it was built, rather
	// than being left zero or reset to the swap time.
	if d1.BuiltAt.IsZero() {
		t.Error("first Up BuiltAt is zero, want the release's build time")
	}
	if !d2.BuiltAt.Equal(d1.BuiltAt) {
		t.Errorf("second Up BuiltAt = %v, want %v (a reused release keeps its build time)", d2.BuiltAt, d1.BuiltAt)
	}
	if rec, err := st.Get("app-main"); err != nil || rec.State != store.StateLive {
		t.Errorf("record = %+v, err = %v, want live", rec, err)
	}
}

func TestRecordTag(t *testing.T) {
	for _, tc := range []struct {
		name       string
		configured string
		applied    []string
		fallback   string
		want       string
	}{
		{"configured wins", "tag:configured", []string{"tag:applied"}, "tag:old", "tag:configured"},
		{"applied when unconfigured", "", []string{"tag:a", "tag:b"}, "tag:old", "tag:a,tag:b"},
		{"fallback when neither is known", "", nil, "tag:old", "tag:old"},
		{"empty when nothing is known", "", nil, "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := recordTag(tc.configured, tc.applied, tc.fallback); got != tc.want {
				t.Errorf("recordTag(%q, %v, %q) = %q, want %q", tc.configured, tc.applied, tc.fallback, got, tc.want)
			}
		})
	}
}

// TestUpUsesRecordBuildAndRun pins the unification: once a record carries build
// and run (written by deploy.Create), the reconciler uses them, not the project's
// configured fallback. Removing the record-wins branch in effective() makes the
// app run the config's command and fails this test.
func TestUpUsesRecordBuildAndRun(t *testing.T) {
	gitAvailable(t)
	ctx := context.Background()

	stateDir := t.TempDir()
	repoURL := newSourceRepo(t, t.TempDir())
	cfg := &config.Config{StateDir: stateDir}
	u := newFakeUnits()
	defer u.closeAll()
	n := &fakeNodes{urls: []string{"https://app-main.tail1234.ts.net"}}
	o, st, _ := newTestOrchestrator(t, cfg, u, n, processProject(repoURL))

	// A building record as deploy.Create would write it: build/run from the
	// request, not the config.
	seed := store.Deployment{
		Name:      "app-main",
		Project:   "app",
		Ref:       "main",
		State:     store.StateBuilding,
		Build:     spec.Build{Command: []string{"echo", "record-build"}},
		Run:       spec.Run{Command: []string{"echo", "record-run"}},
		Ephemeral: true,
		CreatedAt: time.Now(),
		UpdatedAt: time.Now(),
	}
	if err := st.Put(seed); err != nil {
		t.Fatal(err)
	}

	if _, err := o.Up(ctx, "app", "main", "app-main"); err != nil {
		t.Fatalf("Up: %v", err)
	}

	if len(u.runAppCalls) != 1 {
		t.Fatalf("RunApp calls = %d, want 1", len(u.runAppCalls))
	}
	got := u.runAppCalls[0].Args
	if !reflect.DeepEqual(got, []string{"echo", "record-run"}) {
		t.Errorf("app args = %v, want the record's [echo record-run] (config's command must be ignored)", got)
	}

	rec, err := st.Get("app-main")
	if err != nil {
		t.Fatal(err)
	}
	if !rec.Ephemeral {
		t.Error("Ephemeral = false after Up, want the record's true")
	}
}

// TestUpExportsReleaseAndSrcPlaceholders pins the two placeholders that name a
// build's output: ${RELEASE} is the release root (the parent of the checkout,
// where a build's "-o ../x" lands) and ${SRC} is the checkout itself. systemd
// never resolves ExecStart's first token against WorkingDirectory, so a
// deployment that runs a built binary needs ${RELEASE}.
func TestUpExportsReleaseAndSrcPlaceholders(t *testing.T) {
	gitAvailable(t)
	ctx := context.Background()

	stateDir := t.TempDir()
	repoURL := newSourceRepo(t, t.TempDir())
	cfg := &config.Config{StateDir: stateDir}
	u := newFakeUnits()
	defer u.closeAll()
	n := &fakeNodes{urls: []string{"https://app-main.tail1234.ts.net"}}
	o, st, _ := newTestOrchestrator(t, cfg, u, n, processProject(repoURL))

	seed := store.Deployment{
		Name:    "app-main",
		Project: "app",
		Ref:     "main",
		State:   store.StateBuilding,
		Run: spec.Run{
			Command: []string{"${RELEASE}/devcontrol", "--src=${SRC}", "--data=${DATA}"},
		},
		Ephemeral: true,
		CreatedAt: time.Now(),
		UpdatedAt: time.Now(),
	}
	if err := st.Put(seed); err != nil {
		t.Fatal(err)
	}

	live, err := o.Up(ctx, "app", "main", "app-main")
	if err != nil {
		t.Fatalf("Up: %v", err)
	}
	if len(u.runAppCalls) != 1 {
		t.Fatalf("RunApp calls = %d, want 1", len(u.runAppCalls))
	}
	s := u.runAppCalls[0]

	release := filepath.Join(stateDir, "builds", "app", live.Commit)
	src := filepath.Join(release, "src")
	if got := s.Env["RELEASE"]; got != release {
		t.Errorf("Env[RELEASE] = %q, want %q", got, release)
	}
	if got := s.Env["SRC"]; got != src {
		t.Errorf("Env[SRC] = %q, want %q", got, src)
	}
	if s.WorkingDir != src {
		t.Errorf("WorkingDir = %q, want %q (SRC is the working directory)", s.WorkingDir, src)
	}
	want := []string{filepath.Join(release, "devcontrol"), "--src=" + src, "--data=" + filepath.Join(stateDir, "deployments", "app-main", "data")}
	if !reflect.DeepEqual(s.Args, want) {
		t.Errorf("app args = %v, want %v", s.Args, want)
	}
}

// TestUpDeclaredEnvWinsAndIsACommandPlaceholder pins the declared-env
// precedence: the process-derived entries (PORTn/PORT/DATA/PUBLIC_URL/PATH and
// RELEASE/SRC) are laid down first, a declared run.env entry wins over the same
// key, and the merged map is both the unit's environment and run.command's
// placeholder table.
func TestUpDeclaredEnvWinsAndIsACommandPlaceholder(t *testing.T) {
	gitAvailable(t)
	ctx := context.Background()

	stateDir := t.TempDir()
	repoURL := newSourceRepo(t, t.TempDir())
	cfg := &config.Config{StateDir: stateDir}
	u := newFakeUnits()
	defer u.closeAll()
	n := &fakeNodes{urls: []string{"https://app-main.tail1234.ts.net"}}
	o, st, _ := newTestOrchestrator(t, cfg, u, n, processProject(repoURL))

	seed := store.Deployment{
		Name:    "app-main",
		Project: "app",
		Ref:     "main",
		State:   store.StateBuilding,
		Run: spec.Run{
			Command: []string{"run", "--env=${APP_ENV}", "--url=${PUBLIC_URL}"},
			Env: map[string]string{
				"APP_ENV":    "staging",
				"PUBLIC_URL": "https://declared.example",
			},
		},
		Ephemeral: true,
		CreatedAt: time.Now(),
		UpdatedAt: time.Now(),
	}
	if err := st.Put(seed); err != nil {
		t.Fatal(err)
	}

	if _, err := o.Up(ctx, "app", "main", "app-main"); err != nil {
		t.Fatalf("Up: %v", err)
	}
	if len(u.runAppCalls) != 1 {
		t.Fatalf("RunApp calls = %d, want 1", len(u.runAppCalls))
	}
	s := u.runAppCalls[0]

	if got := s.Env["APP_ENV"]; got != "staging" {
		t.Errorf("Env[APP_ENV] = %q, want the declared value", got)
	}
	if got := s.Env["PUBLIC_URL"]; got != "https://declared.example" {
		t.Errorf("Env[PUBLIC_URL] = %q, want the declared value to win over the node URL", got)
	}
	if s.Env["PORT0"] == "" || s.Env["DATA"] == "" {
		t.Errorf("process-derived env missing: %v", s.Env)
	}
	want := []string{"run", "--env=staging", "--url=https://declared.example"}
	if !reflect.DeepEqual(s.Args, want) {
		t.Errorf("app args = %v, want %v (a declared value is a ${NAME} placeholder)", s.Args, want)
	}
}

func TestDownMissingRecordIsNotFound(t *testing.T) {
	ctx := context.Background()
	stateDir := t.TempDir()
	cfg := &config.Config{StateDir: stateDir}
	o, _, _ := newTestOrchestrator(t, cfg, newFakeUnits(), &fakeNodes{})

	err := o.Down(ctx, "never-deployed")
	if !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("Down err = %v, want ErrNotFound", err)
	}
}

func TestDownAlreadyStoppedSucceeds(t *testing.T) {
	gitAvailable(t)
	ctx := context.Background()

	stateDir := t.TempDir()
	repoURL := newSourceRepo(t, t.TempDir())
	cfg := &config.Config{StateDir: stateDir}
	u := newFakeUnits()
	defer u.closeAll()
	n := &fakeNodes{urls: []string{"https://app-main.tail1234.ts.net"}}
	o, _, _ := newTestOrchestrator(t, cfg, u, n, processProject(repoURL))

	if _, err := o.Up(ctx, "app", "main", ""); err != nil {
		t.Fatalf("Up: %v", err)
	}
	if err := o.Down(ctx, "app-main"); err != nil {
		t.Fatalf("first Down: %v", err)
	}
	if err := o.Down(ctx, "app-main"); err != nil {
		t.Fatalf("second Down on stopped record: %v, want nil", err)
	}
}

func TestStatusReturnsStoredRecord(t *testing.T) {
	gitAvailable(t)
	ctx := context.Background()

	stateDir := t.TempDir()
	repoURL := newSourceRepo(t, t.TempDir())
	cfg := &config.Config{StateDir: stateDir}
	u := newFakeUnits()
	defer u.closeAll()
	n := &fakeNodes{urls: []string{"https://app-main.tail1234.ts.net"}}
	o, _, _ := newTestOrchestrator(t, cfg, u, n, processProject(repoURL))

	want, err := o.Up(ctx, "app", "main", "")
	if err != nil {
		t.Fatalf("Up: %v", err)
	}
	got, err := o.Status(ctx, "app-main")
	if err != nil {
		t.Fatalf("Status: %v", err)
	}
	if got.URL != want.URL || got.State != store.StateLive {
		t.Errorf("Status = %+v, want URL %q state live", got, want.URL)
	}
}

// TestOnTransitionFiresExactlyOncePerStateWrite pins the OnTransition contract:
// reconcile emits exactly one transition per state write it performs (starting,
// then live, then stopped), in order, carrying the post-write record. The API
// owns "building", so it never appears here. Removing any emit line makes this
// fail.
func TestOnTransitionFiresExactlyOncePerStateWrite(t *testing.T) {
	gitAvailable(t)
	ctx := context.Background()

	stateDir := t.TempDir()
	repoURL := newSourceRepo(t, t.TempDir())
	cfg := &config.Config{StateDir: stateDir}
	u := newFakeUnits()
	defer u.closeAll()
	url := "https://app-main.tail1234.ts.net"
	n := &fakeNodes{urls: []string{url}}

	var transitions []store.Deployment
	o, _, _ := newTestOrchestratorOpts(t, cfg, u, n, []projects.Project{processProject(repoURL)}, func(o *Options) {
		o.OnTransition = func(d store.Deployment) { transitions = append(transitions, d) }
	})

	if _, err := o.Up(ctx, "app", "main", ""); err != nil {
		t.Fatalf("Up: %v", err)
	}
	if err := o.Down(ctx, "app-main"); err != nil {
		t.Fatalf("Down: %v", err)
	}

	want := []store.State{store.StateStarting, store.StateLive, store.StateStopped}
	got := make([]store.State, 0, len(transitions))
	for _, d := range transitions {
		got = append(got, d.State)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("transition states = %v, want %v", got, want)
	}
	for i, d := range transitions {
		if d.Name != "app-main" {
			t.Errorf("transition[%d].Name = %q, want %q", i, d.Name, "app-main")
		}
		if d.URL != url {
			t.Errorf("transition[%d].URL = %q, want %q (the post-write record)", i, d.URL, url)
		}
	}
}

// TestOnTransitionFiresForFailedBuild pins the markFailed emit: a failed build
// writes exactly one transition, the failed record.
func TestOnTransitionFiresForFailedBuild(t *testing.T) {
	gitAvailable(t)
	ctx := context.Background()

	stateDir := t.TempDir()
	repoURL := newSourceRepo(t, t.TempDir())
	project := processProject(repoURL)
	project.Build = &spec.Build{Command: []string{"false"}}
	cfg := &config.Config{StateDir: stateDir}
	u := newFakeUnits()
	defer u.closeAll()
	n := &fakeNodes{}

	var transitions []store.Deployment
	o, _, _ := newTestOrchestratorOpts(t, cfg, u, n, []projects.Project{project}, func(o *Options) {
		o.OnTransition = func(d store.Deployment) { transitions = append(transitions, d) }
	})

	if _, err := o.Up(ctx, "app", "main", ""); err == nil {
		t.Fatal("Up succeeded, want build failure")
	}
	if len(transitions) != 1 {
		t.Fatalf("transition count = %d, want 1 (failed)", len(transitions))
	}
	if transitions[0].State != store.StateFailed {
		t.Errorf("transition state = %q, want %q", transitions[0].State, store.StateFailed)
	}
}

// TestRestart pins the Restart contract: it restarts only the application unit
// of a live process deployment and, on success, changes nothing (no state
// write, no transition). It refuses a missing record and any non-live or
// non-process record.
func TestRestart(t *testing.T) {
	gitAvailable(t)
	ctx := context.Background()

	newLive := func(t *testing.T) (*Orchestrator, *fakeUnits, *store.Store) {
		t.Helper()
		stateDir := t.TempDir()
		repoURL := newSourceRepo(t, t.TempDir())
		cfg := &config.Config{StateDir: stateDir}
		u := newFakeUnits()
		n := &fakeNodes{urls: []string{"https://app-main.tail1234.ts.net"}}
		o, st, _ := newTestOrchestrator(t, cfg, u, n, processProject(repoURL))
		t.Cleanup(u.closeAll)
		if _, err := o.Up(ctx, "app", "main", ""); err != nil {
			t.Fatalf("Up: %v", err)
		}
		return o, u, st
	}

	tests := []struct {
		name    string
		prepare func(t *testing.T, st *store.Store)
		wantErr bool
	}{
		{name: "live process restarts without a state write"},
		{
			name: "failed is not live",
			prepare: func(t *testing.T, st *store.Store) {
				if _, err := st.Update("app-main", true, func(d *store.Deployment) error { d.State = store.StateFailed; return nil }); err != nil {
					t.Fatal(err)
				}
			},
			wantErr: true,
		},
		{
			name: "stopped is not live",
			prepare: func(t *testing.T, st *store.Store) {
				if _, err := st.Update("app-main", true, func(d *store.Deployment) error { d.State = store.StateStopped; return nil }); err != nil {
					t.Fatal(err)
				}
			},
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			o, u, st := newLive(t)
			if tt.prepare != nil {
				tt.prepare(t, st)
			}
			got, err := o.Restart(ctx, "app-main")
			if tt.wantErr {
				if err == nil {
					t.Fatal("Restart succeeded, want error")
				}
				if len(u.restarted) != 0 {
					t.Errorf("Restart called %d times, want 0", len(u.restarted))
				}
				return
			}
			if err != nil {
				t.Fatalf("Restart: %v", err)
			}
			if got.State != store.StateLive {
				t.Errorf("returned state = %q, want live (unchanged)", got.State)
			}
			if want := []string{"taildeploy-app-main-app"}; !reflect.DeepEqual(u.restarted, want) {
				t.Errorf("Restart called on = %v, want %v", u.restarted, want)
			}
			if rec, err := st.Get("app-main"); err != nil || rec.State != store.StateLive {
				t.Errorf("stored state = %q (err %v), want unchanged live", rec.State, err)
			}
		})
	}

	t.Run("missing record", func(t *testing.T) {
		stateDir := t.TempDir()
		cfg := &config.Config{StateDir: stateDir}
		u := newFakeUnits()
		defer u.closeAll()
		o, _, _ := newTestOrchestrator(t, cfg, u, &fakeNodes{})

		_, err := o.Restart(ctx, "never-deployed")
		if !errors.Is(err, store.ErrNotFound) {
			t.Fatalf("Restart err = %v, want ErrNotFound", err)
		}
		if len(u.restarted) != 0 {
			t.Errorf("Restart called %d times, want 0", len(u.restarted))
		}
	})

	t.Run("emits no transition", func(t *testing.T) {
		stateDir := t.TempDir()
		repoURL := newSourceRepo(t, t.TempDir())
		cfg := &config.Config{StateDir: stateDir}
		u := newFakeUnits()
		defer u.closeAll()
		n := &fakeNodes{urls: []string{"https://app-main.tail1234.ts.net"}}
		var transitions int
		o, _, _ := newTestOrchestratorOpts(t, cfg, u, n, []projects.Project{processProject(repoURL)}, func(o *Options) {
			o.OnTransition = func(store.Deployment) { transitions++ }
		})
		if _, err := o.Up(ctx, "app", "main", ""); err != nil {
			t.Fatal(err)
		}
		transitions = 0
		if _, err := o.Restart(ctx, "app-main"); err != nil {
			t.Fatal(err)
		}
		if transitions != 0 {
			t.Errorf("Restart emitted %d transitions, want 0", transitions)
		}
	})
}

// TestRestartStartsFromTheRecordWhenTheUnitIsGone pins the second half of the
// incident that took two deployments down. systemd-run creates the application
// units with --collect, so a unit whose application has exited is *removed*
// rather than left inactive, and `systemctl restart` answers "Unit ... not
// found" — the exact case a restart is asked for. There is nothing to restart,
// so the deployment is started from its record, the path startup recovery takes
// for a live record with no active unit.
func TestRestartStartsFromTheRecordWhenTheUnitIsGone(t *testing.T) {
	gitAvailable(t)
	ctx := context.Background()

	stateDir := t.TempDir()
	repoURL := newSourceRepo(t, t.TempDir())
	cfg := &config.Config{StateDir: stateDir}
	u := newFakeUnits()
	defer u.closeAll()
	n := &fakeNodes{urls: []string{"https://app-main.tail1234.ts.net", "https://app-main.tail1234.ts.net"}}
	o, st, _ := newTestOrchestrator(t, cfg, u, n, processProject(repoURL))

	if _, err := o.Up(ctx, "app", "main", ""); err != nil {
		t.Fatalf("Up: %v", err)
	}
	unit := units.AppUnitName("app-main")
	if !u.activeUnits[unit] {
		t.Fatalf("%s is not active after Up", unit)
	}
	// The application died, and systemd collected its unit: nothing to restart.
	delete(u.activeUnits, unit)
	u.restartErr = errors.New("units: systemctl --user restart " + unit + ": exit status 5: Unit " + unit + " not found.")
	starts := len(u.runAppCalls)

	rec, err := o.Restart(ctx, "app-main")
	if err != nil {
		t.Fatalf("Restart: %v", err)
	}
	if rec.State != store.StateLive {
		t.Errorf("returned state = %q, want live", rec.State)
	}
	if len(u.restarted) != 1 {
		t.Errorf("Restart attempts = %v, want one attempt on the missing unit", u.restarted)
	}
	if got := len(u.runAppCalls); got != starts+1 {
		t.Errorf("RunApp calls = %d, want %d: one start from the record", got, starts+1)
	}
	if !u.activeUnits[unit] {
		t.Errorf("%s is not active after Restart", unit)
	}
	if stored, err := st.Get("app-main"); err != nil || stored.State != store.StateLive {
		t.Errorf("stored state = %q (err %v), want live", stored.State, err)
	}
}

// TestConcurrentForcedBuildKeepsTheExistingRelease pins the first half: a
// redeploy of a commit reads "no .built marker" before it waits for the global
// build lock, and a *forced* rebuild used to act on that reading even after
// another deployment had built the release. It removed and re-materialized the
// tree, so the checkout the first deployment had just started running from —
// the .git its application looks for included — was taken away underneath it.
//
// The first build is parked inside its build command, which is what guarantees
// the second call reads the marker while it is still absent.
func TestConcurrentForcedBuildKeepsTheExistingRelease(t *testing.T) {
	gitAvailable(t)
	ctx := context.Background()

	stateDir := t.TempDir()
	repoURL := newSourceRepo(t, t.TempDir())
	gate := filepath.Join(t.TempDir(), "gate")
	project := processProject(repoURL)
	project.Build = &spec.Build{Command: []string{"/bin/sh", "-c", "while [ ! -f " + gate + " ]; do sleep 0.05; done"}}

	// The second call signals that it has read the marker and is about to wait
	// for the lock; the gate opens only then, so the ordering is not a race the
	// test hopes to hit.
	twoBuilding := make(chan struct{}, 1)
	cfg := &config.Config{StateDir: stateDir}
	u := newFakeUnits()
	defer u.closeAll()
	n := &fakeNodes{urls: []string{"https://one.tail1234.ts.net", "https://two.tail1234.ts.net"}}
	o, _, _ := newTestOrchestratorOpts(t, cfg, u, n, []projects.Project{project}, func(opts *Options) {
		opts.Logf = func(format string, a ...any) {
			if strings.Contains(fmt.Sprintf(format, a...), "two: building") {
				select {
				case twoBuilding <- struct{}{}:
				default:
				}
			}
		}
	})

	first := make(chan error, 1)
	go func() {
		_, err := o.Up(ctx, "app", "main", "one")
		first <- err
	}()

	srcDir := waitForCheckout(t, stateDir, "app")
	sentinel := filepath.Join(srcDir, "sentinel-from-the-test")
	if err := os.WriteFile(sentinel, []byte("the checkout\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	second := make(chan error, 1)
	go func() {
		_, err := o.up(ctx, project, "main", "two", upRequest{forceBuild: true})
		second <- err
	}()
	select {
	case <-twoBuilding:
	case <-time.After(30 * time.Second):
		t.Fatal("the second call never reached its build")
	}
	if err := os.WriteFile(gate, nil, 0o644); err != nil {
		t.Fatal(err)
	}

	for name, ch := range map[string]chan error{"first": first, "second": second} {
		select {
		case err := <-ch:
			if err != nil {
				t.Fatalf("%s up: %v", name, err)
			}
		case <-time.After(30 * time.Second):
			t.Fatalf("%s up never finished", name)
		}
	}

	if _, err := os.Stat(sentinel); err != nil {
		t.Errorf("the release was discarded and re-materialized under the first deployment: %v", err)
	}
	if _, err := os.Stat(filepath.Join(srcDir, ".git")); err != nil {
		t.Errorf("the release lost its .git: %v", err)
	}
}

// waitForCheckout waits for a build to materialize <stateDir>/builds/<project>/*/src
// and returns that directory.
func waitForCheckout(t *testing.T, stateDir, project string) string {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) {
		matches, err := filepath.Glob(filepath.Join(stateDir, "builds", project, "*", "src"))
		if err != nil {
			t.Fatal(err)
		}
		if len(matches) > 0 {
			return matches[0]
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("no build ever materialized a checkout")
	return ""
}

// TestRedeployForcesRebuildAndReusesURL pins the Redeploy contract: it forces a
// rebuild of the current commit but reuses the node and URL (the node is never
// touched by a rebuild).
func TestRedeployForcesRebuildAndReusesURL(t *testing.T) {
	gitAvailable(t)
	ctx := context.Background()

	stateDir := t.TempDir()
	repoURL := newSourceRepo(t, t.TempDir())
	project := processProject(repoURL)
	// One echo per build run, appended to a file in the checkout, so a forced
	// rebuild is observable even though the commit did not change.
	project.Build = &spec.Build{Command: []string{"sh", "-c", "echo build >> build-count.txt"}}

	cfg := &config.Config{StateDir: stateDir}
	u := newFakeUnits()
	defer u.closeAll()
	url := "https://app-main.tail1234.ts.net"
	n := &fakeNodes{urls: []string{url}}
	o, _, pa := newTestOrchestrator(t, cfg, u, n, project)

	d1, err := o.Up(ctx, "app", "main", "")
	if err != nil {
		t.Fatalf("Up: %v", err)
	}

	d2, err := o.Redeploy(ctx, "app-main")
	if err != nil {
		t.Fatalf("Redeploy: %v", err)
	}

	if d2.URL != d1.URL {
		t.Errorf("Redeploy URL = %q, want reused %q", d2.URL, d1.URL)
	}
	if !reflect.DeepEqual(d2.Ports, d1.Ports) {
		t.Errorf("Redeploy ports = %v, want %v", d2.Ports, d1.Ports)
	}
	if d2.State != store.StateLive {
		t.Errorf("Redeploy state = %q, want live", d2.State)
	}
	if n.upCalls != 1 {
		t.Errorf("nodes.Up called %d times, want 1: the node is reused, not restarted", n.upCalls)
	}
	if _, ok := pa.Snapshot()["app-main"]; !ok {
		t.Error("port block released on redeploy; the node must be left alone")
	}

	data, err := os.ReadFile(filepath.Join(stateDir, "builds", "app", d1.Commit, "src", "build-count.txt"))
	if err != nil {
		t.Fatalf("read build-count.txt: %v", err)
	}
	if lines := strings.Split(strings.TrimSpace(string(data)), "\n"); len(lines) != 2 {
		t.Errorf("build command ran %d times, want 2 (Up + forced Redeploy); file %q", len(lines), string(data))
	}
}

// TestRedeployAcceptsBuilding pins that building is Redeploy's normal entry
// state: the API sets the record to building before dispatching the async job,
// so Redeploy must proceed (force-rebuilding) rather than refuse it.
func TestRedeployAcceptsBuilding(t *testing.T) {
	gitAvailable(t)
	ctx := context.Background()

	stateDir := t.TempDir()
	repoURL := newSourceRepo(t, t.TempDir())
	project := processProject(repoURL)
	project.Build = &spec.Build{Command: []string{"sh", "-c", "echo build >> build-count.txt"}}

	cfg := &config.Config{StateDir: stateDir}
	u := newFakeUnits()
	defer u.closeAll()
	n := &fakeNodes{urls: []string{"https://app-main.tail1234.ts.net"}}
	o, st, _ := newTestOrchestrator(t, cfg, u, n, project)

	if _, err := o.Up(ctx, "app", "main", ""); err != nil {
		t.Fatalf("Up: %v", err)
	}
	// The API's half of the async contract: mark building, then dispatch.
	if _, err := st.Update("app-main", false, func(d *store.Deployment) error {
		d.State = store.StateBuilding
		d.Error = ""
		return nil
	}); err != nil {
		t.Fatalf("mark building: %v", err)
	}

	d, err := o.Redeploy(ctx, "app-main")
	if err != nil {
		t.Fatalf("Redeploy on a building record: %v", err)
	}
	if d.State != store.StateLive {
		t.Errorf("state after Redeploy = %q, want live", d.State)
	}
	data, err := os.ReadFile(filepath.Join(stateDir, "builds", "app", d.Commit, "src", "build-count.txt"))
	if err != nil {
		t.Fatalf("read build-count.txt: %v", err)
	}
	if lines := strings.Split(strings.TrimSpace(string(data)), "\n"); len(lines) != 2 {
		t.Errorf("build command ran %d times, want 2 (Up + forced Redeploy); file %q", len(lines), string(data))
	}
}

// TestRedeployRejectsConflictingStates pins the Redeploy validation: a
// deployment that does not exist, is not a process, or is stopped is refused
// without a rebuild. (building is NOT refused: the API sets building before
// dispatching the async Redeploy, so building is Redeploy's normal entry state.)
func TestRedeployRejectsConflictingStates(t *testing.T) {
	gitAvailable(t)
	ctx := context.Background()

	newLive := func(t *testing.T) (*Orchestrator, *store.Store, string) {
		t.Helper()
		stateDir := t.TempDir()
		repoURL := newSourceRepo(t, t.TempDir())
		project := processProject(repoURL)
		project.Build = &spec.Build{Command: []string{"sh", "-c", "echo build >> build-count.txt"}}
		cfg := &config.Config{StateDir: stateDir}
		u := newFakeUnits()
		n := &fakeNodes{urls: []string{"https://app-main.tail1234.ts.net"}}
		o, st, _ := newTestOrchestrator(t, cfg, u, n, project)
		t.Cleanup(u.closeAll)
		if _, err := o.Up(ctx, "app", "main", ""); err != nil {
			t.Fatalf("Up: %v", err)
		}
		return o, st, stateDir
	}

	tests := []struct {
		name    string
		prepare func(t *testing.T, st *store.Store) store.State
	}{
		{
			name: "stopped",
			prepare: func(t *testing.T, st *store.Store) store.State {
				if _, err := st.Update("app-main", true, func(d *store.Deployment) error { d.State = store.StateStopped; return nil }); err != nil {
					t.Fatal(err)
				}
				return store.StateStopped
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			o, st, stateDir := newLive(t)
			base, err := st.Get("app-main")
			if err != nil {
				t.Fatal(err)
			}
			wantState := tt.prepare(t, st)

			if _, err := o.Redeploy(ctx, "app-main"); err == nil {
				t.Fatal("Redeploy succeeded, want error")
			}

			if rec, err := st.Get("app-main"); err != nil || rec.State != wantState {
				t.Errorf("state after rejected Redeploy = %q (err %v), want unchanged %q", rec.State, err, wantState)
			}
			// No rebuild may have run: the counter stays at the one line Up wrote.
			data, err := os.ReadFile(filepath.Join(stateDir, "builds", "app", base.Commit, "src", "build-count.txt"))
			if err != nil {
				t.Fatalf("read build-count.txt: %v", err)
			}
			if lines := strings.Split(strings.TrimSpace(string(data)), "\n"); len(lines) != 1 {
				t.Errorf("build ran on a rejected Redeploy: %d lines, want 1", len(lines))
			}
		})
	}

	t.Run("missing record", func(t *testing.T) {
		stateDir := t.TempDir()
		cfg := &config.Config{StateDir: stateDir}
		u := newFakeUnits()
		defer u.closeAll()
		o, _, _ := newTestOrchestrator(t, cfg, u, &fakeNodes{}, processProject(newSourceRepo(t, t.TempDir())))

		_, err := o.Redeploy(ctx, "never-deployed")
		if !errors.Is(err, store.ErrNotFound) {
			t.Fatalf("Redeploy err = %v, want ErrNotFound", err)
		}
	})
}

// TestDeleteRemovesRecordPortsAndNodeState pins the Delete contract: the record
// is gone, the port block is released, the node state dir is removed, both
// units are stopped, and builds survive.
func TestDeleteRemovesRecordPortsAndNodeState(t *testing.T) {
	gitAvailable(t)
	ctx := context.Background()

	stateDir := t.TempDir()
	repoURL := newSourceRepo(t, t.TempDir())
	cfg := &config.Config{StateDir: stateDir}
	u := newFakeUnits()
	defer u.closeAll()
	n := &fakeNodes{urls: []string{"https://app-main.tail1234.ts.net"}}
	o, st, pa := newTestOrchestrator(t, cfg, u, n, processProject(repoURL))

	d, err := o.Up(ctx, "app", "main", "")
	if err != nil {
		t.Fatalf("Up: %v", err)
	}

	nodeDir := filepath.Join(stateDir, "nodes", "app-main")
	if err := os.MkdirAll(nodeDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(nodeDir, "state.json"), []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}

	if err := o.Delete(ctx, "app-main"); err != nil {
		t.Fatalf("Delete: %v", err)
	}

	if _, err := st.Get("app-main"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("Get after Delete = %v, want ErrNotFound", err)
	}
	if _, ok := pa.Snapshot()["app-main"]; ok {
		t.Error("port block still assigned after Delete")
	}
	if _, err := os.Stat(nodeDir); !os.IsNotExist(err) {
		t.Errorf("node state dir still exists (stat err = %v)", err)
	}
	if want := []string{"taildeploy-app-main-app"}; !reflect.DeepEqual(u.stopped, want) {
		t.Errorf("stopped units = %v, want %v", u.stopped, want)
	}
	if n.downCalls != 1 {
		t.Errorf("nodes.Down called %d times, want 1", n.downCalls)
	}

	// Builds are deliberately kept.
	if !build.Exists(filepath.Join(stateDir, "builds"), "app", d.Commit) {
		t.Error(".built marker missing after Delete; builds must not be removed")
	}
}

// TestBuildLogWrittenWithCommandOutput pins the build-log contract: a fresh
// build writes <buildsDir>/<project>/<commit>/build.log with the command's output,
// and reusing an existing .built marker does not touch that file.
func TestBuildLogWrittenWithCommandOutput(t *testing.T) {
	gitAvailable(t)
	ctx := context.Background()

	stateDir := t.TempDir()
	repoURL := newSourceRepo(t, t.TempDir())
	project := processProject(repoURL)
	project.Build = &spec.Build{Command: []string{"echo", "built-marker-output"}}
	cfg := &config.Config{StateDir: stateDir}
	u := newFakeUnits()
	defer u.closeAll()
	n := &fakeNodes{urls: []string{"https://app-main.tail1234.ts.net"}}
	o, _, _ := newTestOrchestrator(t, cfg, u, n, project)

	d, err := o.Up(ctx, "app", "main", "")
	if err != nil {
		t.Fatalf("Up: %v", err)
	}

	logPath := filepath.Join(stateDir, "builds", "app", d.Commit, "build.log")
	data, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatalf("read build.log: %v", err)
	}
	if !strings.Contains(string(data), "built-marker-output") {
		t.Errorf("build.log does not contain command output; got %q", string(data))
	}

	// A reused build must not truncate or rewrite the log.
	if f, err := os.OpenFile(logPath, os.O_APPEND|os.O_WRONLY, 0o644); err != nil {
		t.Fatal(err)
	} else {
		if _, err := f.WriteString("sentinel\n"); err != nil {
			f.Close()
			t.Fatal(err)
		}
		f.Close()
	}

	if _, err := o.Up(ctx, "app", "main", ""); err != nil {
		t.Fatalf("second Up (reuse): %v", err)
	}
	data2, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatalf("re-read build.log: %v", err)
	}
	if !strings.Contains(string(data2), "sentinel") {
		t.Error("build.log was truncated/rewritten on a reused build")
	}
	if !strings.Contains(string(data2), "built-marker-output") {
		t.Error("build.log lost the original build output on a reused build")
	}
}

// TestBuildNarrowsTheStateTreeItBuildsIn pins the incident: `git clone` creates
// a release root and its parents 0777 &^ umask — 0775 under the systemd user
// manager's 0002 — and the build's scratch directory, which is what the
// toolchain is handed as TMPDIR, sits under them. A tool that materializes a
// cache under TMPDIR refuses a path another account can write, and the refusal
// is a build step exiting 1 with nothing in its output about permissions: the
// real failure was @swc/core declining to load its native binding, reported as
// a pnpm error. Every directory from the state dir down to the release root is
// forced to 0755 before the build runs.
func TestBuildNarrowsTheStateTreeItBuildsIn(t *testing.T) {
	gitAvailable(t)
	ctx := context.Background()

	// The umask the systemd user manager starts a unit with, so the directories
	// this build creates are created the way they are on the host it reproduces.
	previous := syscall.Umask(0o002)
	defer syscall.Umask(previous)

	stateDir := t.TempDir()
	// The operator's state dir as the daemon found it: 0775, from that umask.
	if err := os.Chmod(stateDir, 0o775); err != nil {
		t.Fatal(err)
	}
	repoURL := newSourceRepo(t, t.TempDir())
	cfg := &config.Config{StateDir: stateDir}
	u := newFakeUnits()
	defer u.closeAll()
	o, _, _ := newTestOrchestrator(t, cfg, u, &fakeNodes{urls: []string{"https://app-main.tail1234.ts.net"}}, processProject(repoURL))

	d, err := o.Up(ctx, "app", "main", "")
	if err != nil {
		t.Fatalf("Up: %v", err)
	}

	buildsDir := filepath.Join(stateDir, "builds")
	for _, dir := range []string{
		stateDir,
		buildsDir,
		filepath.Join(buildsDir, "app"),
		filepath.Join(buildsDir, "app", d.Commit),
	} {
		info, err := os.Stat(dir)
		if err != nil {
			t.Fatalf("stat %s: %v", dir, err)
		}
		if got := info.Mode().Perm(); got&0o022 != 0 {
			t.Errorf("%s mode = %04o, want no group or other write", dir, got)
		}
	}
}

// TestFailedBuildKeepsReleaseInRecord pins the reason the record carries
// Release at all: build-before-swap leaves the previous release running when a
// new commit fails to build, so the record's Commit moves to the failing commit
// while Release must keep naming the release that is actually up. Without it a
// garbage sweep would see the running release as unreferenced and delete it.
func TestFailedBuildKeepsReleaseInRecord(t *testing.T) {
	gitAvailable(t)
	ctx := context.Background()

	stateDir := t.TempDir()
	repoURL := newSourceRepo(t, t.TempDir())
	cfg := &config.Config{StateDir: stateDir}
	u := newFakeUnits()
	defer u.closeAll()
	o, st, _ := newTestOrchestrator(t, cfg, u, &fakeNodes{}, projects.Project{
		Name:  "app",
		URL:   repoURL,
		Build: &spec.Build{Command: []string{"/bin/sh", "-c", "test ! -f FAIL"}},
		Run:   &spec.Run{Command: []string{"true"}},
	})

	first, err := o.Up(ctx, "app", "main", "")
	if err != nil {
		t.Fatalf("first Up: %v", err)
	}
	if first.Release != first.Commit {
		t.Fatalf("Release = %q, want the built commit %q", first.Release, first.Commit)
	}
	// The API's deploy service marks a created deployment tracked; a bare Up
	// does not, and Converge only owns a tracked record.
	if _, err := st.Update("app-main", false, func(cur *store.Deployment) error {
		cur.Tracked = true
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	// Advance main to a commit whose build fails.
	if err := os.WriteFile(filepath.Join(repoURL, "FAIL"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(t, repoURL, "add", "FAIL")
	runGit(t, repoURL, "commit", "-q", "-m", "break the build")

	if _, err := o.Converge(ctx, "app-main"); err == nil {
		t.Fatal("Converge with a failing build succeeded, want error")
	}
	rec, err := st.Get("app-main")
	if err != nil {
		t.Fatal(err)
	}
	if rec.State != store.StateFailed {
		t.Errorf("state = %q, want failed", rec.State)
	}
	if rec.Commit == first.Commit {
		t.Error("Commit did not move to the failing commit")
	}
	if rec.Release != first.Release {
		t.Errorf("Release = %q, want %q (the release still running)", rec.Release, first.Release)
	}
}

// TestBuildRefusedBelowMinFree pins the free-space guard: a build refuses to
// start when the state filesystem has less than gc.min_free free, and the
// deployment is marked failed rather than a compiler dying partway through.
func TestBuildRefusedBelowMinFree(t *testing.T) {
	gitAvailable(t)
	ctx := context.Background()

	stateDir := t.TempDir()
	repoURL := newSourceRepo(t, t.TempDir())
	cfg := &config.Config{StateDir: stateDir}
	cfg.GC.MinFree = math.MaxInt64 // no filesystem can satisfy this
	u := newFakeUnits()
	defer u.closeAll()
	o, st, _ := newTestOrchestrator(t, cfg, u, &fakeNodes{}, processProject(repoURL))

	_, err := o.Up(ctx, "app", "main", "")
	if err == nil || !strings.Contains(err.Error(), "insufficient disk") {
		t.Fatalf("Up error = %v, want an insufficient-disk error", err)
	}
	rec, gerr := st.Get("app-main")
	if gerr != nil {
		t.Fatal(gerr)
	}
	if rec.State != store.StateFailed {
		t.Errorf("state = %q, want failed", rec.State)
	}
	// The build never ran, so no release directory was created.
	if entries, _ := os.ReadDir(filepath.Join(stateDir, "builds")); len(entries) != 0 {
		t.Errorf("builds dir has %d entries, want none: the build must not have started", len(entries))
	}
}

// TestSweepReleases pins the collector's reachability rule end to end: a release
// named by a record's Commit or its Release is kept, an unreferenced or
// incomplete one is removed, an in-flight build is spared, and the emptied
// project directory goes with its last release.
func TestSweepReleases(t *testing.T) {
	stateDir := t.TempDir()
	cfg := &config.Config{StateDir: stateDir}
	o, st, _ := newTestOrchestrator(t, cfg, newFakeUnits(), &fakeNodes{})

	builds := filepath.Join(stateDir, "builds")
	mk := func(project, commit string, built bool) {
		t.Helper()
		root := filepath.Join(builds, project, commit)
		if err := os.MkdirAll(root, 0o755); err != nil {
			t.Fatal(err)
		}
		if built {
			if err := os.WriteFile(filepath.Join(root, ".built"), nil, 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}
	mk("app", "bycommit", true)  // referenced through Commit
	mk("app", "byrelease", true) // referenced only through Release (a failed build moved Commit on)
	mk("app", "orphan", true)    // unreferenced
	mk("app", "incomplete", false)
	mk("solo", "only", true) // its removal empties the project dir

	for _, d := range []store.Deployment{
		{Name: "one", Project: "app", Commit: "bycommit", Release: "bycommit", State: store.StateLive},
		{Name: "two", Project: "app", Commit: "failed-commit", Release: "byrelease", State: store.StateFailed},
	} {
		if err := st.Put(d); err != nil {
			t.Fatal(err)
		}
	}

	// An in-flight build is protected even though no record names it yet.
	done := o.reserveRelease("app", "orphan")
	res, err := o.SweepReleases(context.Background())
	if err != nil {
		t.Fatalf("SweepReleases: %v", err)
	}
	if res.Deleted != 2 {
		t.Errorf("first sweep Deleted = %d, want 2 (incomplete, solo/only)", res.Deleted)
	}
	if _, err := os.Stat(filepath.Join(builds, "app", "orphan")); err != nil {
		t.Errorf("in-flight release was removed: %v", err)
	}
	done()

	res, err = o.SweepReleases(context.Background())
	if err != nil {
		t.Fatalf("SweepReleases: %v", err)
	}
	if res.Deleted != 1 {
		t.Errorf("second sweep Deleted = %d, want 1 (orphan)", res.Deleted)
	}
	for _, keep := range []string{"app/bycommit", "app/byrelease"} {
		if _, err := os.Stat(filepath.Join(builds, keep)); err != nil {
			t.Errorf("referenced release %s was removed: %v", keep, err)
		}
	}
	for _, gone := range []string{"app/orphan", "app/incomplete", "solo/only"} {
		if _, err := os.Stat(filepath.Join(builds, gone)); !os.IsNotExist(err) {
			t.Errorf("collectable release %s survived (stat err = %v)", gone, err)
		}
	}
	if _, err := os.Stat(filepath.Join(builds, "solo")); !os.IsNotExist(err) {
		t.Errorf("emptied project dir survived (stat err = %v)", err)
	}
}
