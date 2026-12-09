package api

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/drewlyton/taildeploy/internal/events"
	"github.com/drewlyton/taildeploy/internal/lockfile"
	"github.com/drewlyton/taildeploy/internal/store"
)

func TestLogsAppTail(t *testing.T) {
	at := newTestAPI(t, nil)
	seedRecord(t, at.st, liveProcessRecord("app-main"))

	var gotUnit string
	var gotTail int
	at.units.journalFn = func(ctx context.Context, unit string, lines int) ([]string, error) {
		gotUnit = unit
		gotTail = lines
		return []string{"one", "two"}, nil
	}

	rr := doRequest(t, at.a.Handler(), "GET", "/deployments/app-main/logs?stream=app&tail=3", "", nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rr.Code)
	}
	if gotUnit != "taildeploy-app-main-app" {
		t.Errorf("Journal unit = %q, want taildeploy-app-main-app", gotUnit)
	}
	if gotTail != 3 {
		t.Errorf("Journal tail = %d, want 3", gotTail)
	}
	if rr.Body.String() != "one\ntwo\n" {
		t.Errorf("body = %q, want \"one\\ntwo\\n\"", rr.Body.String())
	}
	if ct := rr.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/plain") {
		t.Errorf("Content-Type = %q, want text/plain", ct)
	}
}

func TestLogsAppFollowSSE(t *testing.T) {
	at := newTestAPI(t, nil)
	seedRecord(t, at.st, liveProcessRecord("app-main"))

	at.units.followFn = func(ctx context.Context, unit string, tail int, sink func(string) error) error {
		for _, line := range []string{"a", "b"} {
			if err := sink(line); err != nil {
				return err
			}
		}
		return nil
	}

	rr := doRequest(t, at.a.Handler(), "GET", "/deployments/app-main/logs?stream=app&follow=1", "", nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rr.Code)
	}
	if ct := rr.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/event-stream") {
		t.Errorf("Content-Type = %q, want text/event-stream", ct)
	}
	if rr.Body.String() != "data: a\n\ndata: b\n\n" {
		t.Errorf("body = %q, want SSE-framed lines", rr.Body.String())
	}
}

// TestLogsAppTailAfterUnitStops pins the incident fix: a deployment whose unit
// has stopped still serves its application log. The current-invocation read
// yields nothing (a stopped --collect unit has no InvocationID), so the handler
// falls back to the by-unit read, the way `journalctl -u <unit>` does.
func TestLogsAppTailAfterUnitStops(t *testing.T) {
	at := newTestAPI(t, nil)
	rec := liveProcessRecord("app-main")
	rec.State = store.StateFailed
	rec.Error = "units: application unit taildeploy-app-main-app exited during startup"
	seedRecord(t, at.st, rec)

	at.units.journalFn = func(ctx context.Context, unit string, lines int) ([]string, error) {
		return nil, nil // no current invocation: the unit is not running
	}
	at.units.activeFn = func(context.Context, string) (bool, error) { return false, nil }
	at.units.journalUnitFn = func(ctx context.Context, unit string, lines int) ([]string, error) {
		if unit != "taildeploy-app-main-app" {
			t.Errorf("JournalUnit unit = %q, want taildeploy-app-main-app", unit)
		}
		if lines != 200 {
			t.Errorf("JournalUnit lines = %d, want the requested 200", lines)
		}
		return []string{
			"failed to create mock OIDC listener: listen tcp 127.0.0.1:31602: bind: address already in use",
			"taildeploy-app-main-app.service: Main process exited, code=exited, status=1/FAILURE",
		}, nil
	}

	rr := doRequest(t, at.a.Handler(), "GET", "/deployments/app-main/logs?stream=app", "", nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rr.Code)
	}
	want := "failed to create mock OIDC listener: listen tcp 127.0.0.1:31602: bind: address already in use\n" +
		"taildeploy-app-main-app.service: Main process exited, code=exited, status=1/FAILURE\n"
	if rr.Body.String() != want {
		t.Errorf("body = %q, want the stopped unit's last output %q", rr.Body.String(), want)
	}
	if n := at.units.journalUnitReads(); n != 1 {
		t.Errorf("JournalUnit reads = %d, want 1", n)
	}
}

// TestLogsAppTailLiveStaysScoped pins that the fallback is narrow: when the
// current-invocation read returns lines, the by-unit read is never touched —
// the node's scoped-read guarantee is untouched.
func TestLogsAppTailLiveStaysScoped(t *testing.T) {
	at := newTestAPI(t, nil)
	seedRecord(t, at.st, liveProcessRecord("app-main"))

	at.units.journalFn = func(ctx context.Context, unit string, lines int) ([]string, error) {
		return []string{"current line"}, nil
	}
	at.units.activeFn = func(context.Context, string) (bool, error) { return true, nil }
	at.units.journalUnitFn = func(ctx context.Context, unit string, lines int) ([]string, error) {
		t.Error("JournalUnit called on the live path")
		return []string{"stale"}, nil
	}

	rr := doRequest(t, at.a.Handler(), "GET", "/deployments/app-main/logs?stream=app", "", nil)
	if rr.Body.String() != "current line\n" {
		t.Errorf("body = %q, want the current invocation's line", rr.Body.String())
	}
	if n := at.units.journalUnitReads(); n != 0 {
		t.Errorf("JournalUnit reads = %d, want 0 on the live path", n)
	}
}

// TestLogsAppFollowAfterUnitStops pins that a follow of a stopped deployment
// replays its last output and ends, rather than streaming nothing.
func TestLogsAppFollowAfterUnitStops(t *testing.T) {
	at := newTestAPI(t, nil)
	rec := liveProcessRecord("app-main")
	rec.State = store.StateFailed
	seedRecord(t, at.st, rec)

	at.units.followFn = func(ctx context.Context, unit string, tail int, sink func(string) error) error {
		return nil // no current invocation: the unit is not running
	}
	at.units.activeFn = func(context.Context, string) (bool, error) { return false, nil }
	at.units.journalUnitFn = func(ctx context.Context, unit string, lines int) ([]string, error) {
		return []string{"boom", "status=1/FAILURE"}, nil
	}

	rr := doRequest(t, at.a.Handler(), "GET", "/deployments/app-main/logs?stream=app&follow=1", "", nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rr.Code)
	}
	if ct := rr.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/event-stream") {
		t.Errorf("Content-Type = %q, want text/event-stream", ct)
	}
	if rr.Body.String() != "data: boom\n\ndata: status=1/FAILURE\n\n" {
		t.Errorf("body = %q, want the stopped unit's last output", rr.Body.String())
	}
	if n := at.units.journalUnitReads(); n != 1 {
		t.Errorf("JournalUnit reads = %d, want 1", n)
	}
}

// TestLogsAppFollowLiveUnchanged pins that a running unit's follow path still
// streams the current invocation and never reads by unit name.
func TestLogsAppFollowLiveUnchanged(t *testing.T) {
	at := newTestAPI(t, nil)
	seedRecord(t, at.st, liveProcessRecord("app-main"))

	at.units.followFn = func(ctx context.Context, unit string, tail int, sink func(string) error) error {
		return sink("live")
	}
	at.units.journalUnitFn = func(ctx context.Context, unit string, lines int) ([]string, error) {
		t.Error("JournalUnit called on the live follow path")
		return nil, nil
	}

	rr := doRequest(t, at.a.Handler(), "GET", "/deployments/app-main/logs?stream=app&follow=1", "", nil)
	if rr.Body.String() != "data: live\n\n" {
		t.Errorf("body = %q, want the live line", rr.Body.String())
	}
	if n := at.units.journalUnitReads(); n != 0 {
		t.Errorf("JournalUnit reads = %d, want 0", n)
	}
}

// TestLogsBuildTailAfterStop pins that the build log — a plain file, not a
// journal read — is still served for a stopped or failed deployment.
func TestLogsBuildTailAfterStop(t *testing.T) {
	at := newTestAPI(t, nil)
	rec := liveProcessRecord("app-main")
	rec.State = store.StateFailed
	seedRecord(t, at.st, rec)

	logPath := filepath.Join(at.stateDir, "builds", rec.Project, rec.Commit, "build.log")
	if err := os.MkdirAll(filepath.Dir(logPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(logPath, []byte("compiling...\nbuild failed\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	rr := doRequest(t, at.a.Handler(), "GET", "/deployments/app-main/logs?stream=build", "", nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rr.Code)
	}
	if rr.Body.String() != "compiling...\nbuild failed\n" {
		t.Errorf("body = %q, want the build log", rr.Body.String())
	}
}

func TestLogsBuildTail(t *testing.T) {
	at := newTestAPI(t, nil)
	rec := liveProcessRecord("app-main")
	seedRecord(t, at.st, rec)

	logPath := filepath.Join(at.stateDir, "builds", rec.Project, rec.Commit, "build.log")
	if err := os.MkdirAll(filepath.Dir(logPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(logPath, []byte("l1\nl2\nl3\nl4\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	rr := doRequest(t, at.a.Handler(), "GET", "/deployments/app-main/logs?stream=build&tail=2", "", nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rr.Code)
	}
	if rr.Body.String() != "l3\nl4\n" {
		t.Errorf("body = %q, want last two lines", rr.Body.String())
	}
}

func TestLogsBuildTailMissingFileIsEmpty(t *testing.T) {
	at := newTestAPI(t, nil)
	seedRecord(t, at.st, liveProcessRecord("app-main"))

	rr := doRequest(t, at.a.Handler(), "GET", "/deployments/app-main/logs?stream=build", "", nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rr.Code)
	}
	if rr.Body.Len() != 0 {
		t.Errorf("body = %q, want empty for a missing build log", rr.Body.String())
	}
}

func TestLogsValidation(t *testing.T) {
	at := newTestAPI(t, nil)
	seedRecord(t, at.st, liveProcessRecord("app-main"))

	for _, q := range []string{"stream=bogus", "tail=abc", "tail=-1"} {
		t.Run(q, func(t *testing.T) {
			rr := doRequest(t, at.a.Handler(), "GET", "/deployments/app-main/logs?"+q, "", nil)
			if rr.Code != http.StatusBadRequest {
				t.Fatalf("status = %d, want 400", rr.Code)
			}
			assertErrorCode(t, rr, "bad_request")
		})
	}

	rr := doRequest(t, at.a.Handler(), "GET", "/deployments/nope/logs", "", nil)
	if rr.Code != http.StatusNotFound {
		t.Fatalf("missing status = %d, want 404", rr.Code)
	}
	assertErrorCode(t, rr, "not_found")
}

// TestLogsTakeNoStoreLock is the mutation check for invariant 6: the log
// handler reads the record via store.Get (no lock) and then touches only
// journald or the build.log file. If it ever called store.Update/Put it would
// block on the lockfile held here and the request would time out.
func TestLogsTakeNoStoreLock(t *testing.T) {
	at := newTestAPI(t, nil)
	rec := liveProcessRecord("app-main")
	seedRecord(t, at.st, rec)

	// A build log to read on the build path.
	logPath := filepath.Join(at.stateDir, "builds", rec.Project, rec.Commit, "build.log")
	if err := os.MkdirAll(filepath.Dir(logPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(logPath, []byte("build line\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	at.units.journalFn = func(ctx context.Context, unit string, lines int) ([]string, error) {
		return []string{"app line"}, nil
	}

	// Hold the store's lifecycle lock for the whole request.
	release, err := lockfile.Acquire(filepath.Join(at.stateDir, "deployments", ".lock"))
	if err != nil {
		t.Fatal(err)
	}
	defer release()

	for _, path := range []string{
		"/deployments/app-main/logs?stream=app",
		"/deployments/app-main/logs?stream=build",
	} {
		req := httptest.NewRequest("GET", path, nil)
		rr, ok := serveWithTimeout(t, at.a.Handler(), req, 2*time.Second)
		if !ok {
			t.Fatalf("log handler blocked on the store lock for %s; the log path must not acquire it", path)
		}
		if rr.Code != http.StatusOK {
			t.Fatalf("%s status = %d, want 200", path, rr.Code)
		}
	}
}

// streamingRecorder is a thread-safe http.ResponseWriter + http.Flusher that
// lets a test read the handler's output while another goroutine writes to it.
type streamingRecorder struct {
	header http.Header
	mu     sync.Mutex
	body   bytes.Buffer
	wrote  bool
	code   int
}

func newStreamingRecorder() *streamingRecorder {
	return &streamingRecorder{header: make(http.Header)}
}

func (s *streamingRecorder) Header() http.Header { return s.header }
func (s *streamingRecorder) WriteHeader(code int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.wrote {
		s.wrote = true
		s.code = code
	}
}
func (s *streamingRecorder) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.body.Write(p)
	return len(p), nil
}
func (s *streamingRecorder) Flush() {}
func (s *streamingRecorder) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.body.String()
}
func (s *streamingRecorder) StatusCode() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.code
}

// TestEventsStream pins the SSE wire format (a transition with a RFC3339 "at")
// and proves the stream stops when the client disconnects. The retry loop is
// the deterministic way to cross the subscribe barrier without sleeping: a
// publish that lands before the handler subscribes is lost by design.
func TestEventsStream(t *testing.T) {
	at := newTestAPI(t, nil)

	ctx, cancel := context.WithCancel(context.Background())
	req := httptest.NewRequest("GET", "/events", nil)
	req = req.WithContext(ctx)
	rec := newStreamingRecorder()
	done := make(chan struct{})
	go func() {
		at.a.Handler().ServeHTTP(rec, req)
		close(done)
	}()

	atTime := fixedTime
	wantFrame := "event: transition\n" +
		"data: {\"name\":\"app-main\",\"state\":\"live\",\"url\":\"https://app-main.example.ts.net\",\"commit\":\"abc\",\"at\":\"" +
		atTime.Format("2006-01-02T15:04:05Z07:00") + "\"}\n\n"

	ticker := time.NewTicker(time.Millisecond)
	defer ticker.Stop()
	timeout := time.After(2 * time.Second)
	for {
		at.hub.Transition("app-main", "live", "https://app-main.example.ts.net", "abc", atTime)
		if strings.Contains(rec.String(), wantFrame) {
			break
		}
		select {
		case <-timeout:
			t.Fatal("transition was never delivered to the event stream")
		case <-ticker.C:
		}
	}

	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/event-stream") {
		t.Errorf("Content-Type = %q, want text/event-stream", ct)
	}
	if cc := rec.Header().Get("Cache-Control"); cc != "no-cache" {
		t.Errorf("Cache-Control = %q, want no-cache", cc)
	}

	// Stop on client disconnect.
	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("events handler did not stop on context cancellation")
	}
}

func TestWriteSSEEventRemovedJSON(t *testing.T) {
	var buf bytes.Buffer
	if err := writeSSEEvent(&buf, events.Event{Type: "removed", RemovedName: "x"}); err != nil {
		t.Fatal(err)
	}
	if want := "event: removed\ndata: {\"name\":\"x\"}\n\n"; buf.String() != want {
		t.Errorf("got %q, want %q", buf.String(), want)
	}
}

// captureWriter records every write and signals ch (non-blocking) so a test can
// synchronize with the tailer's output without sleeping.
type captureWriter struct {
	mu   sync.Mutex
	data []byte
	ch   chan struct{}
}

func (c *captureWriter) Write(p []byte) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.data = append(c.data, p...)
	select {
	case c.ch <- struct{}{}:
	default:
	}
	return len(p), nil
}

func (c *captureWriter) String() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return string(c.data)
}

// TestFollowBuildLog tails a growing file: lines appended after the tailer
// starts are emitted, a file that does not exist yet is waited for, and
// cancellation stops the loop.
func TestFollowBuildLog(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "build.log")

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	cw := &captureWriter{ch: make(chan struct{}, 1)}
	done := make(chan error, 1)
	go func() {
		done <- followBuildLog(ctx, path, func(line string) error {
			_, err := fmt.Fprintf(cw, "%s\n", line)
			return err
		}, time.Millisecond)
	}()

	// The file does not exist yet: nothing is emitted, the tailer waits.
	if err := os.WriteFile(path, []byte("first\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	waitCapture(t, cw.ch)
	if got := cw.String(); got != "first\n" {
		t.Fatalf("after first write, got %q, want %q", got, "first\n")
	}

	// Appended bytes are picked up on the next poll.
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString("second\n"); err != nil {
		f.Close()
		t.Fatal(err)
	}
	f.Close()
	waitCapture(t, cw.ch)
	if got := cw.String(); got != "first\nsecond\n" {
		t.Fatalf("after append, got %q, want %q", got, "first\nsecond\n")
	}

	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("followBuildLog did not stop on cancellation")
	}
}

// waitCapture waits for the next write signal without sleeping.
func waitCapture(t *testing.T, ch chan struct{}) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for the tailer to emit a line")
	}
}
