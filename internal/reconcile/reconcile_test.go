package reconcile

import (
	"context"
	"errors"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/drewlyton/taildeploy/internal/build"
	"github.com/drewlyton/taildeploy/internal/config"
	"github.com/drewlyton/taildeploy/internal/nodes"
	"github.com/drewlyton/taildeploy/internal/ports"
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

// fakeUnits is the units.Manager seam. RunApp starts a real loopback listener
// on PORT0 so the (real) units.Probe has something to connect to, which is how
// the readiness step is exercised without systemd.
type fakeUnits struct {
	runNodeCalled bool
	runAppCalls   []units.AppSpec
	runAppErr     error
	stopped       []string
	listeners     map[string]net.Listener
}

var _ units.Manager = (*fakeUnits)(nil)

func newFakeUnits() *fakeUnits {
	return &fakeUnits{listeners: map[string]net.Listener{}}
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
	if ln, ok := f.listeners[unit]; ok {
		_ = ln.Close()
		delete(f.listeners, unit)
	}
	port := s.Env["PORT0"]
	if port == "" {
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
	if ln, ok := f.listeners[unit]; ok {
		_ = ln.Close()
		delete(f.listeners, unit)
	}
	return nil
}

func (f *fakeUnits) Active(ctx context.Context, unit string) (bool, error) { return false, nil }
func (f *fakeUnits) Journal(ctx context.Context, unit string, lines int) ([]string, error) {
	return nil, nil
}
func (f *fakeUnits) Remove(ctx context.Context, unit string) error { return nil }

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
	repo := filepath.Join(parent, "src")
	if err := os.MkdirAll(repo, 0o755); err != nil {
		t.Fatal(err)
	}
	runGit(t, repo, "init", "-q")
	runGit(t, repo, "config", "user.email", "test@example.invalid")
	runGit(t, repo, "config", "user.name", "test")
	if err := os.WriteFile(filepath.Join(repo, "app.txt"), []byte("hello\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(t, repo, "add", "app.txt")
	runGit(t, repo, "commit", "-q", "-m", "one")
	runGit(t, repo, "branch", "-M", "main")
	return repo
}

// --- orchestrator helper ---------------------------------------------------

func newTestOrchestrator(t *testing.T, cfg *config.Config, u *fakeUnits, n *fakeNodes) (*Orchestrator, *store.Store, *ports.Allocator) {
	t.Helper()
	st, err := store.Open(filepath.Join(cfg.StateDir, "deployments"))
	if err != nil {
		t.Fatal(err)
	}
	pa, err := ports.Open(cfg.StateDir)
	if err != nil {
		t.Fatal(err)
	}
	return New(Options{Config: cfg, Store: st, Ports: pa, Units: u, Nodes: n}), st, pa
}

func processRepo(url string) config.Repo {
	return config.Repo{
		Name: "app",
		URL:  url,
		Build: config.Build{
			Command: nil, // a checkout with no build command still "builds"
		},
		Run: config.Run{
			Command: []string{"true"},
			Ports:   1,
			Health:  "",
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
	cfg := &config.Config{StateDir: stateDir, Repos: []config.Repo{processRepo(repoURL)}}
	u := newFakeUnits()
	defer u.closeAll()
	n := &fakeNodes{
		active:    false, // force Up down the node path, so it stops inside Up
		upReached: make(chan struct{}, 1),
		upBlock:   make(chan struct{}),
	}
	o, st, _ := newTestOrchestrator(t, cfg, u, n)

	// A live deployment, as a redeploy would find.
	live := store.Deployment{
		Name: "app-main", Repo: "app", Ref: "main", Kind: "process",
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

func TestUpBuildFailureLeavesFailedAndStartsNothing(t *testing.T) {
	gitAvailable(t)
	ctx := context.Background()

	stateDir := t.TempDir()
	repoURL := newSourceRepo(t, t.TempDir())
	repo := processRepo(repoURL)
	repo.Build.Command = []string{"false"} // always fails

	cfg := &config.Config{StateDir: stateDir, Repos: []config.Repo{repo}}
	u := newFakeUnits()
	defer u.closeAll()
	n := &fakeNodes{}
	o, st, _ := newTestOrchestrator(t, cfg, u, n)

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

func TestUpNodeNeverReadyLeavesFailedAndStartsNoApp(t *testing.T) {
	gitAvailable(t)
	ctx := context.Background()

	stateDir := t.TempDir()
	repoURL := newSourceRepo(t, t.TempDir())
	cfg := &config.Config{StateDir: stateDir, Repos: []config.Repo{processRepo(repoURL)}}
	u := newFakeUnits()
	defer u.closeAll()
	n := &fakeNodes{upErr: nodes.ErrNotReady}
	o, st, _ := newTestOrchestrator(t, cfg, u, n)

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

func TestUpReusesPersistedURL(t *testing.T) {
	gitAvailable(t)
	ctx := context.Background()

	stateDir := t.TempDir()
	repoURL := newSourceRepo(t, t.TempDir())
	cfg := &config.Config{StateDir: stateDir, Repos: []config.Repo{processRepo(repoURL)}}
	u := newFakeUnits()
	defer u.closeAll()
	first := "https://app-main.tail1234.ts.net"
	second := "https://app-main.tail5678.ts.net"
	n := &fakeNodes{urls: []string{first, second}}
	o, st, _ := newTestOrchestrator(t, cfg, u, n)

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
	if rec, err := st.Get("app-main"); err != nil || rec.State != store.StateLive {
		t.Errorf("record = %+v, err = %v, want live", rec, err)
	}
}

func TestDownThenUpReusesPortBlockAndURL(t *testing.T) {
	gitAvailable(t)
	ctx := context.Background()

	stateDir := t.TempDir()
	repoURL := newSourceRepo(t, t.TempDir())
	cfg := &config.Config{StateDir: stateDir, Repos: []config.Repo{processRepo(repoURL)}}
	u := newFakeUnits()
	defer u.closeAll()
	url := "https://app-main.tail1234.ts.net"
	n := &fakeNodes{urls: []string{url, url}}
	o, st, pa := newTestOrchestrator(t, cfg, u, n)

	d1, err := o.Up(ctx, "app", "main", "")
	if err != nil {
		t.Fatalf("first Up: %v", err)
	}

	if err := o.Down(ctx, "app-main"); err != nil {
		t.Fatalf("Down: %v", err)
	}
	rec, err := st.Get("app-main")
	if err != nil {
		t.Fatalf("Get after Down: %v", err)
	}
	if rec.State != store.StateStopped {
		t.Fatalf("state after Down = %q, want stopped", rec.State)
	}
	assigned, ok := pa.Assigned("app-main")
	if !ok || !reflect.DeepEqual(assigned, d1.Ports) {
		t.Fatalf("ports kept after Down = %v (ok=%v), want %v", assigned, ok, d1.Ports)
	}

	d2, err := o.Up(ctx, "app", "main", "")
	if err != nil {
		t.Fatalf("second Up: %v", err)
	}
	if d2.URL != d1.URL {
		t.Errorf("URL after re-Up = %q, want %q", d2.URL, d1.URL)
	}
	if !reflect.DeepEqual(d2.Ports, d1.Ports) {
		t.Errorf("ports after re-Up = %v, want %v", d2.Ports, d1.Ports)
	}
	if n.upCalls != 2 {
		t.Errorf("nodes.Up called %d times, want 2 (node was stopped, then restarted)", n.upCalls)
	}
	if n.downCalls != 1 {
		t.Errorf("nodes.Down called %d times, want 1", n.downCalls)
	}
}

func TestUpNonProcessReturnsErrorWithoutTouchingAnything(t *testing.T) {
	gitAvailable(t)
	ctx := context.Background()

	stateDir := t.TempDir()
	repoURL := newSourceRepo(t, t.TempDir())
	static := config.Repo{
		Name:  "site",
		URL:   repoURL,
		Build: config.Build{Output: "dist"}, // static, not process
	}
	cfg := &config.Config{StateDir: stateDir, Repos: []config.Repo{static}}
	u := newFakeUnits()
	defer u.closeAll()
	n := &fakeNodes{}
	o, st, pa := newTestOrchestrator(t, cfg, u, n)

	_, err := o.Up(ctx, "site", "main", "")
	if !errors.Is(err, ErrNotImplemented) {
		t.Fatalf("Up err = %v, want ErrNotImplemented", err)
	}

	if _, err := st.Get("site-main"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("Get = %v, want ErrNotFound (no record may be written)", err)
	}
	if _, ok := pa.Assigned("site-main"); ok {
		t.Error("port block allocated for a static repo; must not touch the allocator")
	}
	if _, err := os.Stat(filepath.Join(stateDir, "mirrors")); !os.IsNotExist(err) {
		t.Errorf("mirrors dir exists (err=%v); EnsureMirror must not be called", err)
	}
	if len(u.runAppCalls) != 0 || u.runNodeCalled || n.upCalls != 0 {
		t.Error("started a unit for a static repo; must not touch units or nodes")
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
	cfg := &config.Config{StateDir: stateDir, Repos: []config.Repo{processRepo(repoURL)}}
	u := newFakeUnits()
	defer u.closeAll()
	n := &fakeNodes{urls: []string{"https://app-main.tail1234.ts.net"}}
	o, _, _ := newTestOrchestrator(t, cfg, u, n)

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
	cfg := &config.Config{StateDir: stateDir, Repos: []config.Repo{processRepo(repoURL)}}
	u := newFakeUnits()
	defer u.closeAll()
	n := &fakeNodes{urls: []string{"https://app-main.tail1234.ts.net"}}
	o, _, _ := newTestOrchestrator(t, cfg, u, n)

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
