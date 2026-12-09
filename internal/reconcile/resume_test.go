package reconcile

import (
	"context"
	"errors"
	"path/filepath"
	"reflect"
	"strconv"
	"sync"
	"testing"

	"github.com/drewlyton/taildeploy/internal/config"
	"github.com/drewlyton/taildeploy/internal/ports"
	"github.com/drewlyton/taildeploy/internal/projects"
	"github.com/drewlyton/taildeploy/internal/store"
)

// resumeFixture builds an orchestrator over a real (temporary) source project and
// the injectable fakes, with the node *down* — the state a stopped deployment
// leaves behind. A resume must bring it back from the same node state
// directory, which is what keeps the URL stable.
func resumeFixture(t *testing.T, mutate func(*Options)) (*Orchestrator, *store.Store, *fakeUnits, *fakeNodes, *ports.Allocator, string) {
	t.Helper()
	gitAvailable(t)
	stateDir := t.TempDir()
	repoURL := newSourceRepo(t, t.TempDir())
	cfg := &config.Config{StateDir: stateDir}
	u := newFakeUnits()
	t.Cleanup(u.closeAll)
	n := &fakeNodes{active: false, urls: []string{"https://app-main.tail1234.ts.net"}}
	o, st, pa := newTestOrchestratorOpts(t, cfg, u, n, []projects.Project{processProject(repoURL)}, mutate)
	return o, st, u, n, pa, runGit(t, repoURL, "rev-parse", "HEAD")
}

// seedStopped writes a stopped record and gives the allocator the same block
// the record carries, exactly as a real creation would have left the two: the
// block is allocated once through the allocator and persisted, so a resume
// reuses it rather than allocating a new one.
func seedStopped(t *testing.T, st *store.Store, pa *ports.Allocator, commit string) store.Deployment {
	t.Helper()
	block, err := pa.Block("app-main", 1)
	if err != nil {
		t.Fatalf("allocate block: %v", err)
	}
	rec := trackedRecord("app-main", commit, store.StateStopped)
	rec.Ports = block
	seedRecord(t, st, rec)
	return rec
}

// TestResumeReusesURLBlockAndNodeState pins the point of resume: a stopped
// deployment comes back at the same URL and the same port block, without a
// delete-and-recreate. The URL is stable only because the node is re-started
// from the same state directory and the persisted block is reused; the test
// asserts both directly rather than trusting that Up happens to do the right
// thing.
func TestResumeReusesURLBlockAndNodeState(t *testing.T) {
	ctx := context.Background()
	o, st, u, n, pa, commit := resumeFixture(t, nil)
	want := seedStopped(t, st, pa, commit)

	claimed, err := o.BeginResume("app-main")
	if err != nil {
		t.Fatalf("BeginResume: %v", err)
	}
	if claimed.State != store.StateBuilding {
		t.Errorf("claimed state = %q, want building", claimed.State)
	}
	if claimed.URL != want.URL {
		t.Errorf("claimed URL = %q, want the stored %q", claimed.URL, want.URL)
	}
	if !reflect.DeepEqual(claimed.Ports, want.Ports) {
		t.Errorf("claimed ports = %v, want the stored %v", claimed.Ports, want.Ports)
	}

	live, err := o.Resume(ctx, "app-main")
	if err != nil {
		t.Fatalf("Resume: %v", err)
	}
	if live.State != store.StateLive {
		t.Fatalf("state = %q, want live", live.State)
	}
	if live.URL != want.URL {
		t.Errorf("URL = %q, want unchanged %q", live.URL, want.URL)
	}
	if !reflect.DeepEqual(live.Ports, want.Ports) {
		t.Errorf("ports = %v, want unchanged %v", live.Ports, want.Ports)
	}

	if n.upCalls != 1 {
		t.Fatalf("nodes.Up called %d times, want 1 (the node comes back, it is not left down)", n.upCalls)
	}
	spec := n.specsSeen[len(n.specsSeen)-1]
	if wantDir := filepath.Join(o.cfg.StateDir, "nodes", "app-main"); spec.StateDir != wantDir {
		t.Errorf("node state dir = %q, want %q: the URL is stable only if the node state dir is reused", spec.StateDir, wantDir)
	}
	if spec.Port != want.Ports[0] {
		t.Errorf("node port = %d, want the stored block's %d", spec.Port, want.Ports[0])
	}
	if len(u.runAppCalls) != 1 {
		t.Fatalf("RunApp called %d times, want 1", len(u.runAppCalls))
	}
	if got, wantPort := u.runAppCalls[0].Env["PORT0"], strconv.Itoa(want.Ports[0]); got != wantPort {
		t.Errorf("app PORT0 = %q, want the reused block's %q", got, wantPort)
	}
}

// TestBeginResumeRefusesNonStopped pins the guard: only a stopped deployment
// can be claimed, so resume can never silently restart a live or in-flight one.
func TestBeginResumeRefusesNonStopped(t *testing.T) {
	for _, state := range []store.State{store.StateLive, store.StateFailed, store.StateBuilding, store.StateStarting} {
		t.Run(string(state), func(t *testing.T) {
			o, st, u, n, _, commit := resumeFixture(t, nil)
			seedRecord(t, st, trackedRecord("app-main", commit, state))

			if _, err := o.BeginResume("app-main"); err == nil {
				t.Fatal("BeginResume succeeded, want an error for a non-stopped record")
			}
			rec, err := st.Get("app-main")
			if err != nil {
				t.Fatal(err)
			}
			if rec.State != state {
				t.Errorf("state after rejected BeginResume = %q, want unchanged %q", rec.State, state)
			}
			if len(u.runAppCalls) != 0 || n.upCalls != 0 {
				t.Error("a rejected BeginResume must not start anything")
			}
		})
	}
}

// TestResumeWithoutClaimDoesNotRevive pins the other half of the seam: Resume
// is only the continuation. Called on a stopped record without a preceding
// BeginResume it still refuses, because it goes through Up, which never leaves
// stopped. This is what keeps revival impossible except via the explicit claim.
func TestResumeWithoutClaimDoesNotRevive(t *testing.T) {
	ctx := context.Background()
	o, st, u, _, pa, commit := resumeFixture(t, nil)
	seedStopped(t, st, pa, commit)

	if _, err := o.Resume(ctx, "app-main"); !errors.Is(err, errConcurrentStop) {
		t.Fatalf("Resume err = %v, want errConcurrentStop", err)
	}
	if len(u.runAppCalls) != 0 {
		t.Errorf("RunApp called %d times, want 0: Resume alone must not revive a stop", len(u.runAppCalls))
	}
	rec, err := st.Get("app-main")
	if err != nil {
		t.Fatal(err)
	}
	if rec.State != store.StateStopped {
		t.Errorf("state = %q, want stopped", rec.State)
	}
}

// TestResumeStopAfterClaimWins pins docs/07 invariant 2 for resume: a stop that
// lands in the window between the claim and the continuation still wins. A
// deliberate stop is never reversed, not even by an in-flight revival.
func TestResumeStopAfterClaimWins(t *testing.T) {
	ctx := context.Background()
	o, st, u, _, pa, commit := resumeFixture(t, nil)
	seedStopped(t, st, pa, commit)

	if _, err := o.BeginResume("app-main"); err != nil {
		t.Fatalf("BeginResume: %v", err)
	}
	if err := o.Down(ctx, "app-main"); err != nil {
		t.Fatalf("Down: %v", err)
	}

	if _, err := o.Resume(ctx, "app-main"); !errors.Is(err, errConcurrentStop) {
		t.Fatalf("Resume err = %v, want errConcurrentStop", err)
	}
	if len(u.runAppCalls) != 0 {
		t.Errorf("RunApp called %d times, want 0: a stop after the claim still wins", len(u.runAppCalls))
	}
	rec, err := st.Get("app-main")
	if err != nil {
		t.Fatal(err)
	}
	if rec.State != store.StateStopped {
		t.Errorf("state = %q, want stopped", rec.State)
	}
}

// TestBeginResumeEmitsBuildingOnce pins that the claim publishes the one
// transition it writes. The UI learns about the resume from this event; a
// duplicate or a missing one desyncs the list until its next poll.
func TestBeginResumeEmitsBuildingOnce(t *testing.T) {
	var states []store.State
	o, st, _, _, pa, commit := resumeFixture(t, func(opt *Options) {
		opt.OnTransition = func(d store.Deployment) { states = append(states, d.State) }
	})
	seedStopped(t, st, pa, commit)

	if _, err := o.BeginResume("app-main"); err != nil {
		t.Fatalf("BeginResume: %v", err)
	}
	if len(states) != 1 || states[0] != store.StateBuilding {
		t.Fatalf("transitions = %v, want exactly [building]", states)
	}
}

// TestBeginResumeIsAtomic pins the claim against concurrent resumes: exactly
// one of many racing callers may leave stopped. Without the guard inside
// store.Update (rather than a read-then-write), two callers could both see
// stopped and both dispatch a build.
func TestBeginResumeIsAtomic(t *testing.T) {
	o, st, _, _, pa, commit := resumeFixture(t, nil)
	seedStopped(t, st, pa, commit)

	const n = 8
	var wg sync.WaitGroup
	var mu sync.Mutex
	succeeded := 0
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := o.BeginResume("app-main"); err == nil {
				mu.Lock()
				succeeded++
				mu.Unlock()
			}
		}()
	}
	wg.Wait()

	if succeeded != 1 {
		t.Fatalf("%d concurrent BeginResume calls succeeded, want exactly 1", succeeded)
	}
}
