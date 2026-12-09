package api

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/drewlyton/taildeploy/internal/config"
	"github.com/drewlyton/taildeploy/internal/events"
	"github.com/drewlyton/taildeploy/internal/jobs"
	"github.com/drewlyton/taildeploy/internal/nodes"
	"github.com/drewlyton/taildeploy/internal/ports"
	"github.com/drewlyton/taildeploy/internal/projects"
	"github.com/drewlyton/taildeploy/internal/reconcile"
	"github.com/drewlyton/taildeploy/internal/spec"
	"github.com/drewlyton/taildeploy/internal/store"
	"github.com/drewlyton/taildeploy/internal/units"
)

// fixedTime is the clock every test API reports, so timestamps are asserted
// exactly rather than match-anything.
var fixedTime = time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)

// --- fakes -----------------------------------------------------------------

// fakeUnits is the units.Manager seam for the API. It scripts Journal and
// Follow and records Stop/Restart, so handlers are driven without systemd.
type fakeUnits struct {
	mu         sync.Mutex
	journalFn  func(ctx context.Context, unit string, lines int) ([]string, error)
	followFn   func(ctx context.Context, unit string, tail int, sink func(string) error) error
	activeFn   func(ctx context.Context, unit string) (bool, error)
	stopped    []string
	restarted  []string
	restartErr error

	// journalUnitCalls counts JournalUnit reads, the stopped-deployment
	// fallback. It must stay 0 on the live path so the unchanged scoped read is
	// demonstrable.
	journalUnitCalls int
	journalUnitFn    func(ctx context.Context, unit string, lines int) ([]string, error)

	// listeners are the real loopback listeners RunApp opens on PORT0, so the
	// (real) readiness probe has something to connect to and Active reports a
	// unit running. Tests that stub the deployment path never populate it.
	listeners map[string]net.Listener
}

var _ units.Manager = (*fakeUnits)(nil)

func (f *fakeUnits) RunNode(context.Context, units.NodeSpec) error { return nil }

// RunApp starts a real loopback listener on PORT0 (when the spec has one), the
// way reconcile's fake does, so a test can drive the real readiness probe
// through the API without systemd.
func (f *fakeUnits) RunApp(_ context.Context, s units.AppSpec) error {
	port := s.Env["PORT0"]
	if port == "" {
		return nil
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.listeners == nil {
		f.listeners = map[string]net.Listener{}
	}
	unit := s.UnitName()
	if ln, ok := f.listeners[unit]; ok {
		_ = ln.Close()
		delete(f.listeners, unit)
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

func (f *fakeUnits) closeAll() {
	f.mu.Lock()
	defer f.mu.Unlock()
	for unit, ln := range f.listeners {
		_ = ln.Close()
		delete(f.listeners, unit)
	}
}

func (f *fakeUnits) Stop(_ context.Context, unit string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.stopped = append(f.stopped, unit)
	if ln, ok := f.listeners[unit]; ok {
		_ = ln.Close()
		delete(f.listeners, unit)
	}
	return nil
}
func (f *fakeUnits) Restart(_ context.Context, unit string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.restarted = append(f.restarted, unit)
	return f.restartErr
}
func (f *fakeUnits) Active(ctx context.Context, unit string) (bool, error) {
	if f.activeFn != nil {
		return f.activeFn(ctx, unit)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.listeners[unit] != nil, nil
}
func (f *fakeUnits) Journal(ctx context.Context, unit string, lines int) ([]string, error) {
	if f.journalFn != nil {
		return f.journalFn(ctx, unit, lines)
	}
	return nil, nil
}
func (f *fakeUnits) JournalUnit(ctx context.Context, unit string, lines int) ([]string, error) {
	f.mu.Lock()
	f.journalUnitCalls++
	f.mu.Unlock()
	if f.journalUnitFn != nil {
		return f.journalUnitFn(ctx, unit, lines)
	}
	return nil, nil
}
func (f *fakeUnits) journalUnitReads() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.journalUnitCalls
}
func (f *fakeUnits) Follow(ctx context.Context, unit string, tail int, sink func(string) error) error {
	if f.followFn != nil {
		return f.followFn(ctx, unit, tail, sink)
	}
	return nil
}
func (f *fakeUnits) Listeners(context.Context, string) ([]int, error) { return nil, nil }

func (f *fakeUnits) restartedUnits() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.restarted...)
}

// fakeNodes is the nodes.Manager seam.
type fakeNodes struct {
	mu        sync.Mutex
	upFn      func(context.Context, nodes.Spec) (nodes.Ready, error)
	downCalls int
}

var _ nodes.Manager = (*fakeNodes)(nil)

func (f *fakeNodes) Up(ctx context.Context, s nodes.Spec) (nodes.Ready, error) {
	if f.upFn != nil {
		return f.upFn(ctx, s)
	}
	return nodes.Ready{URL: "https://" + s.Name + ".ts.net"}, nil
}
func (f *fakeNodes) Down(ctx context.Context, s nodes.Spec) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.downCalls++
	return nil
}
func (f *fakeNodes) Active(context.Context, nodes.Spec) (bool, error)   { return false, nil }
func (f *fakeNodes) Tags(context.Context, nodes.Spec) ([]string, error) { return nil, nil }

// syncBuffer is a mutex-guarded buffer so the Logf hook can be read after a
// request that logged from another goroutine (the async build dispatch).
type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}
func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

// --- setup -----------------------------------------------------------------

type apiTest struct {
	a        *API
	st       *store.Store
	pa       *ports.Allocator
	rs       *projects.Store
	hub      *events.Hub
	units    *fakeUnits
	nodes    *fakeNodes
	cfg      *config.Config
	stateDir string
	logBuf   *syncBuffer
}

// newTestAPI builds a fully wired API over real store/ports/reconcile with the
// fake unit/node seams, all rooted in a fresh temp dir. mutate can override
// Options (identity, clock, BuildsDir, ...) before New runs.
func newTestAPI(t *testing.T, mutate func(*Options)) *apiTest {
	t.Helper()
	stateDir := t.TempDir()

	cfg := &config.Config{
		StateDir: stateDir,
		Tag:      "tag:preview",
		Identity: false,
	}

	st, err := store.Open(filepath.Join(stateDir, "deployments"))
	if err != nil {
		t.Fatal(err)
	}
	pa, err := ports.Open(stateDir)
	if err != nil {
		t.Fatal(err)
	}
	rs, err := projects.Open(stateDir)
	if err != nil {
		t.Fatal(err)
	}

	u := &fakeUnits{}
	n := &fakeNodes{}
	hub := events.NewHub()
	// Wire the orchestrator's transitions into the hub the API serves, as serve
	// does, so the SSE side of a state write is exercised too.
	orch := reconcile.New(reconcile.Options{
		Config: cfg, Store: st, Ports: pa, Projects: rs, Units: u, Nodes: n,
		OnTransition: func(d store.Deployment) {
			hub.Transition(d.Name, string(d.State), d.URL, d.Commit, d.UpdatedAt)
		},
	})
	runner := jobs.New()
	logBuf := &syncBuffer{}

	opts := Options{
		Config:   cfg,
		Store:    st,
		Ports:    pa,
		Projects: rs,
		Orch:     orch,
		Units:    u,
		Hub:      hub,
		Jobs:     runner,
		Now:      func() time.Time { return fixedTime },
		Logf: func(format string, a ...any) {
			fmt.Fprintf(logBuf, format, a...)
			fmt.Fprintln(logBuf)
		},
	}
	if mutate != nil {
		mutate(&opts)
	}

	a, err := New(opts)
	if err != nil {
		t.Fatal(err)
	}
	return &apiTest{
		a:        a,
		st:       st,
		pa:       pa,
		rs:       rs,
		hub:      hub,
		units:    u,
		nodes:    n,
		cfg:      cfg,
		stateDir: stateDir,
		logBuf:   logBuf,
	}
}

// doRequest serves one request through the handler synchronously.
func doRequest(t *testing.T, h http.Handler, method, target, body string, headers map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	var rdr io.Reader
	if body != "" {
		rdr = strings.NewReader(body)
	}
	req := httptest.NewRequest(method, target, rdr)
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	return rr
}

// serveWithTimeout serves req in a goroutine and reports whether it returned
// within timeout. It is the deterministic way to prove a handler did NOT block
// (e.g. the async create, or the lock-free log path). A caller that gets ok
// == false must not read rr.
func serveWithTimeout(t *testing.T, h http.Handler, req *http.Request, timeout time.Duration) (*httptest.ResponseRecorder, bool) {
	t.Helper()
	rr := httptest.NewRecorder()
	done := make(chan struct{})
	go func() {
		h.ServeHTTP(rr, req)
		close(done)
	}()
	select {
	case <-done:
		return rr, true
	case <-time.After(timeout):
		return rr, false
	}
}

func decodeJSON(t *testing.T, rr *httptest.ResponseRecorder, v any) {
	t.Helper()
	if err := json.Unmarshal(rr.Body.Bytes(), v); err != nil {
		t.Fatalf("decode response: %v\n%s", err, rr.Body.String())
	}
}

func seedRecord(t *testing.T, st *store.Store, d store.Deployment) {
	t.Helper()
	if err := st.Put(d); err != nil {
		t.Fatal(err)
	}
}

// --- git fixture (real temporary repository, as internal/git's tests do) ----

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

// newSourceRepo creates a real source project with one commit on "main" and
// returns its path, so real Resolve/RemoteHeads/DefaultBranch can be exercised.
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

// processProject is a hand-built process project for projects.json in API tests.
func processProject(url string) projects.Project {
	return projects.Project{
		Name: "app",
		URL:  url,
		Run:  &spec.Run{Command: []string{"true"}, Ports: 1},
	}
}

// addProject adds a project to the test API's projects.json.
func addProject(t *testing.T, at *apiTest, r projects.Project) {
	t.Helper()
	if err := at.rs.Add(r); err != nil {
		t.Fatal(err)
	}
}

// addProjectNamed adds a deployable project under an explicit name.
func addProjectNamed(t *testing.T, at *apiTest, name, url string) {
	t.Helper()
	addProject(t, at, projects.Project{Name: name, URL: url, Run: &spec.Run{Command: []string{"true"}, Ports: 1}})
}

// liveProcessRecord is a ready-to-seed live deployment record.
func liveProcessRecord(name string) store.Deployment {
	return store.Deployment{
		Name:      name,
		Project:   "app",
		Ref:       "main",
		Commit:    "0123456789abcdef0123456789abcdef01234567",
		State:     store.StateLive,
		URL:       "https://" + name + ".example.ts.net",
		Ports:     []int{32100},
		Tag:       "tag:preview",
		Tracked:   true,
		CreatedAt: fixedTime,
		UpdatedAt: fixedTime,
	}
}
