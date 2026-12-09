package reconcile

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/drewlyton/taildeploy/internal/jobs"
	"github.com/drewlyton/taildeploy/internal/store"
)

// --- fakes -----------------------------------------------------------------

type fakeLister struct {
	ds  []store.Deployment
	err error
}

func (f *fakeLister) List() ([]store.Deployment, error) { return f.ds, f.err }

type fakeConverger struct {
	mu      sync.Mutex
	calls   []string
	stops   []string
	err     error
	entered chan string   // signalled (non-blocking) at the start of each call
	block   chan struct{} // when non-nil, each call waits on it
}

func (f *fakeConverger) Converge(ctx context.Context, name string) (store.Deployment, error) {
	f.mu.Lock()
	f.calls = append(f.calls, name)
	f.mu.Unlock()
	if f.entered != nil {
		f.entered <- name
	}
	if f.block != nil {
		select {
		case <-f.block:
		case <-ctx.Done():
			return store.Deployment{}, ctx.Err()
		}
	}
	return store.Deployment{Name: name}, f.err
}

func (f *fakeConverger) StopExpired(ctx context.Context, name string) error {
	f.mu.Lock()
	f.stops = append(f.stops, name)
	f.mu.Unlock()
	if f.entered != nil {
		f.entered <- name
	}
	return nil
}

func (f *fakeConverger) called() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.calls...)
}

func (f *fakeConverger) stopped() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.stops...)
}

// fakeRunner models the shared per-name slot: Run records that it was asked,
// blocks while the slot is held, then runs fn. *jobs.Runner is the real one;
// this fake makes "the loop dispatched through the slot" observable and its
// ordering deterministic.
type fakeRunner struct {
	entered chan string
	release chan struct{}
}

func (r *fakeRunner) Run(name string, fn func() error) error {
	r.entered <- name
	<-r.release
	return fn()
}

func pollRec(name string, state store.State, tracked bool) store.Deployment {
	return store.Deployment{Name: name, State: state, Tracked: tracked}
}

// --- tests -----------------------------------------------------------------

// TestLoopSchedulesOnlyPollable pins poll eligibility: only tracked
// live/failed records are scheduled; untracked, stopped, and in-flight records
// are ignored.
func TestLoopSchedulesOnlyPollable(t *testing.T) {
	conv := &fakeConverger{entered: make(chan string, 8)}
	l := NewLoop(LoopOptions{
		Store: &fakeLister{ds: []store.Deployment{
			pollRec("live", store.StateLive, true),
			pollRec("failed", store.StateFailed, true),
			pollRec("stopped", store.StateStopped, true),
			pollRec("building", store.StateBuilding, true),
			pollRec("starting", store.StateStarting, true),
			pollRec("untracked", store.StateLive, false),
		}},
		Converger: conv,
		Runner:    jobs.New(),
	})

	if n := l.PollOnce(context.Background()); n != 2 {
		t.Fatalf("PollOnce scheduled %d converges, want 2 (live + failed)", n)
	}
	got := map[string]bool{}
	for i := 0; i < 2; i++ {
		got[<-conv.entered] = true
	}
	if !got["live"] || !got["failed"] || len(got) != 2 {
		t.Errorf("converged names = %v, want {live, failed}", got)
	}
}

// TestLoopCoalescesOneConvergePerName pins docs/07 invariant 3 at the sweep
// level: a tick that arrives while a name already has a converge queued or
// running schedules nothing for it, so there is never a queue of more than one.
// Removing the pending guard makes the second PollOnce schedule a second
// converge, which this test catches.
func TestLoopCoalescesOneConvergePerName(t *testing.T) {
	conv := &fakeConverger{entered: make(chan string, 4), block: make(chan struct{})}
	defer close(conv.block)
	l := NewLoop(LoopOptions{
		Store:     &fakeLister{ds: []store.Deployment{pollRec("app-main", store.StateLive, true)}},
		Converger: conv,
		Runner:    jobs.New(),
	})

	if n := l.PollOnce(context.Background()); n != 1 {
		t.Fatalf("first PollOnce scheduled %d, want 1", n)
	}
	<-conv.entered // the converge is now running

	if n := l.PollOnce(context.Background()); n != 0 {
		t.Fatalf("second PollOnce scheduled %d, want 0 (coalesced behind the in-flight converge)", n)
	}
	if calls := conv.called(); len(calls) != 1 {
		t.Errorf("converge calls = %v, want exactly 1", calls)
	}
}

// TestLoopRunsConvergesThroughTheRunner pins that the loop dispatches through
// the shared per-name Runner rather than calling Converge itself: a converge
// scheduled while the slot is held waits, and only runs when the slot is
// released. That is what makes the loop and the API share one slot per name. A
// loop that bypassed the Runner would never signal runner.entered, which the
// first select catches.
func TestLoopRunsConvergesThroughTheRunner(t *testing.T) {
	const name = "app-main"
	conv := &fakeConverger{entered: make(chan string, 4)}
	runner := &fakeRunner{entered: make(chan string, 4), release: make(chan struct{})}
	l := NewLoop(LoopOptions{
		Store:     &fakeLister{ds: []store.Deployment{pollRec(name, store.StateLive, true)}},
		Converger: conv,
		Runner:    runner,
	})

	if n := l.PollOnce(context.Background()); n != 1 {
		t.Fatalf("PollOnce scheduled %d, want 1", n)
	}

	select {
	case got := <-runner.entered:
		if got != name {
			t.Errorf("Runner.Run name = %q, want %q", got, name)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the loop did not dispatch through the Runner (it must share the per-name slot with the API)")
	}

	// The slot is held: the converge must not have run yet.
	if calls := conv.called(); len(calls) != 0 {
		t.Fatalf("converge ran while the slot was held: %v", calls)
	}

	close(runner.release)
	select {
	case <-conv.entered:
	case <-time.After(2 * time.Second):
		t.Fatal("converge did not run after the slot was released")
	}
}

// TestLoopRunPollsThenStopsOnCancel pins the Run shape: it sweeps immediately,
// then returns when the context is done.
func TestLoopRunPollsThenStopsOnCancel(t *testing.T) {
	conv := &fakeConverger{entered: make(chan string, 4)}
	l := NewLoop(LoopOptions{
		Store:     &fakeLister{ds: []store.Deployment{pollRec("app-main", store.StateLive, true)}},
		Converger: conv,
		Runner:    jobs.New(),
		Interval:  time.Hour, // never actually ticks during the test
	})

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		l.Run(ctx)
		close(done)
	}()

	select {
	case <-conv.entered:
	case <-time.After(2 * time.Second):
		t.Fatal("Run did not poll immediately")
	}
	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("Run did not return after cancel")
	}
}

// TestLoopReapsExpiredInsteadOfConverging pins the TTL wiring in the poll: an
// expired temporary record is scheduled to stop, not to converge, while a
// non-expired tracked record still converges. A stopped expired record is left
// alone entirely.
func TestLoopReapsExpiredInsteadOfConverging(t *testing.T) {
	now := time.Date(2026, 1, 10, 12, 0, 0, 0, time.UTC)
	expired := store.Deployment{
		Name: "old", State: store.StateLive, Tracked: true,
		Temporary: true, TTLDays: 7, ExpiresAt: now.Add(-time.Hour),
	}
	gone := store.Deployment{
		Name: "gone", State: store.StateStopped, Tracked: true,
		Temporary: true, TTLDays: 7, ExpiresAt: now.Add(-time.Hour),
	}
	conv := &fakeConverger{entered: make(chan string, 8)}
	l := NewLoop(LoopOptions{
		Store:     &fakeLister{ds: []store.Deployment{expired, gone, pollRec("live", store.StateLive, true)}},
		Converger: conv,
		Runner:    jobs.New(),
		Now:       func() time.Time { return now },
	})

	if n := l.PollOnce(context.Background()); n != 2 {
		t.Fatalf("PollOnce scheduled %d, want 2 (one stop + one converge)", n)
	}
	for i := 0; i < 2; i++ {
		<-conv.entered
	}
	if got := conv.stopped(); len(got) != 1 || got[0] != "old" {
		t.Errorf("stopped = %v, want [old]", got)
	}
	if got := conv.called(); len(got) != 1 || got[0] != "live" {
		t.Errorf("converged = %v, want [live]", got)
	}
}

// TestLoopListErrorIsNotFatal pins that a store read failure is logged and the
// sweep is a no-op, not a crash or a stuck loop.
func TestLoopListErrorIsNotFatal(t *testing.T) {
	conv := &fakeConverger{entered: make(chan string, 1)}
	l := NewLoop(LoopOptions{
		Store:     &fakeLister{err: errors.New("boom")},
		Converger: conv,
		Runner:    jobs.New(),
	})
	if n := l.PollOnce(context.Background()); n != 0 {
		t.Errorf("PollOnce = %d, want 0 on a list error", n)
	}
}
