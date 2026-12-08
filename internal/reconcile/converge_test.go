package reconcile

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/drewlyton/taildeploy/internal/config"
	"github.com/drewlyton/taildeploy/internal/spec"
	"github.com/drewlyton/taildeploy/internal/store"
)

// TestConvergeResolvesRefAtRunTime pins the supersession mechanism at the
// Converge seam: the ref is resolved when Converge runs, not when it was
// scheduled, so a converge that was queued for an older commit lands on the
// newest one. It also pins that the node and its URL are reused, not recreated.
func TestConvergeResolvesRefAtRunTime(t *testing.T) {
	ctx := context.Background()
	o, st, u, n, repoURL, c1 := recoverFixture(t, processRepo(""))

	seedRecord(t, st, trackedRecord("app-main", c1, store.StateLive))

	// A newer commit lands on the tracked branch after the converge was
	// (notionally) scheduled.
	if err := os.WriteFile(filepath.Join(repoURL, "app.txt"), []byte("two\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	c2 := commitAll(t, repoURL, "two")
	if c2 == c1 {
		t.Fatal("second commit did not advance HEAD")
	}

	got, err := o.Converge(ctx, "app-main")
	if err != nil {
		t.Fatalf("Converge: %v", err)
	}
	if got.Commit != c2 {
		t.Errorf("converged commit = %q, want the ref's current %q (resolve at run time)", got.Commit, c2)
	}
	if got.State != store.StateLive {
		t.Errorf("state = %q, want live", got.State)
	}
	if got.URL != "https://app-main.tail1234.ts.net" {
		t.Errorf("URL = %q, want the reused stored URL", got.URL)
	}
	if n.upCalls != 0 {
		t.Errorf("nodes.Up called %d times, want 0: the node is reused across a converge", n.upCalls)
	}
	after := len(u.runAppCalls)

	// A second converge with the ref unmoved is a no-op: it must not restart a
	// healthy release.
	if _, err := o.Converge(ctx, "app-main"); err != nil {
		t.Fatalf("second Converge: %v", err)
	}
	if len(u.runAppCalls) != after {
		t.Errorf("RunApp called again on an unmoved ref: %d -> %d", after, len(u.runAppCalls))
	}
}

// TestConvergeIgnoresStatesThePollDoesNotOwn pins poll eligibility: untracked
// records, a deliberate stop, and an in-flight operation are all left alone.
// The commit is deliberately stale (not the ref's), so a Converge missing its
// `pollable` guard would resolve a moved ref and call up, which this test
// catches.
func TestConvergeIgnoresStatesThePollDoesNotOwn(t *testing.T) {
	ctx := context.Background()
	o, st, u, _, _, _ := recoverFixture(t, processRepo(""))

	const stale = "0000000000000000000000000000000000000000"

	untracked := trackedRecord("app-untracked", stale, store.StateLive)
	untracked.Tracked = false
	seedRecord(t, st, untracked)

	stopped := trackedRecord("app-stopped", stale, store.StateStopped)
	seedRecord(t, st, stopped)

	building := trackedRecord("app-building", stale, store.StateBuilding)
	seedRecord(t, st, building)

	for _, name := range []string{"app-untracked", "app-stopped", "app-building"} {
		if _, err := o.Converge(ctx, name); err != nil {
			t.Fatalf("Converge(%s): %v", name, err)
		}
	}

	if len(u.runAppCalls) != 0 {
		t.Errorf("RunApp called %d times, want 0", len(u.runAppCalls))
	}
	for name, want := range map[string]store.State{
		"app-untracked": store.StateLive,
		"app-stopped":   store.StateStopped,
		"app-building":  store.StateBuilding,
	} {
		got, err := st.Get(name)
		if err != nil {
			t.Fatal(err)
		}
		if got.State != want {
			t.Errorf("%s state = %q, want unchanged %q", name, got.State, want)
		}
	}
}

// TestConvergeRetriesFailedWhenRefMoved pins that a failed tracked deployment is
// pollable: a fixed commit on the branch is picked up automatically instead of
// needing a manual redeploy.
func TestConvergeRetriesFailedWhenRefMoved(t *testing.T) {
	ctx := context.Background()
	o, st, _, _, repoURL, c1 := recoverFixture(t, processRepo(""))

	seedRecord(t, st, trackedRecord("app-main", c1, store.StateFailed))

	if err := os.WriteFile(filepath.Join(repoURL, "app.txt"), []byte("two\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	c2 := commitAll(t, repoURL, "two")

	got, err := o.Converge(ctx, "app-main")
	if err != nil {
		t.Fatalf("Converge: %v", err)
	}
	if got.State != store.StateLive || got.Commit != c2 {
		t.Errorf("failed tracked deployment = state %q commit %q, want live at %q", got.State, got.Commit, c2)
	}
}

// TestConvergeUnknownRepoErrors pins that a record whose repo is gone cannot be
// converged and reports why, rather than silently doing nothing.
func TestConvergeUnknownRepoErrors(t *testing.T) {
	ctx := context.Background()
	cfg := &config.Config{StateDir: t.TempDir()}
	u := newFakeUnits()
	defer u.closeAll()
	o, st, _ := newTestOrchestrator(t, cfg, u, &fakeNodes{})

	rec := trackedRecord("app-main", "deadbeef", store.StateLive)
	rec.Repo = "gone"
	rec.Run = spec.Run{Command: []string{"true"}, Ports: 1}
	seedRecord(t, st, rec)

	if _, err := o.Converge(ctx, "app-main"); err == nil {
		t.Fatal("Converge succeeded, want an unknown-repo error")
	}
	if len(u.runAppCalls) != 0 {
		t.Errorf("RunApp called %d times, want 0", len(u.runAppCalls))
	}
}

// commitAll stages every change in dir and commits, returning the new HEAD.
func commitAll(t *testing.T, dir, msg string) string {
	t.Helper()
	runGit(t, dir, "add", "-A")
	runGit(t, dir, "commit", "-q", "-m", msg)
	return runGit(t, dir, "rev-parse", "HEAD")
}

// TestPollAndRecoveryDoNotReviveAStop pins docs/07 invariant 2 at the reference
// the poll and recovery use: a converge that finds the record already stopped
// must not treat it as a down-then-up, because the stop may have landed in the
// window between the converge's decision (an ls-remote) and its call to up.
// reviveStopped=false is that guard; when it is dropped, the first up below
// revives the stopped record and the test fails. The second half proves the
// guard is the switch: an explicit Up still revives, which is what makes
// down-then-up work.
func TestPollAndRecoveryDoNotReviveAStop(t *testing.T) {
	ctx := context.Background()
	o, st, u, _, _, c1 := recoverFixture(t, processRepo(""))
	repo, ok := o.repos.Get("app")
	if !ok {
		t.Fatal("repo app not configured")
	}
	seedRecord(t, st, trackedRecord("app-main", c1, store.StateStopped))

	// The poll/recovery path: reviveStopped=false.
	if _, err := o.up(ctx, repo, "main", "app-main", false, false); !errors.Is(err, errConcurrentStop) {
		t.Fatalf("up(reviveStopped=false) err = %v, want errConcurrentStop", err)
	}
	if len(u.runAppCalls) != 0 {
		t.Fatalf("RunApp called %d times, want 0: a stop must not be revived", len(u.runAppCalls))
	}
	if rec, err := st.Get("app-main"); err != nil || rec.State != store.StateStopped {
		t.Fatalf("state = %q (err %v), want stopped", rec.State, err)
	}

	// An explicit revival (reviveStopped=true) still brings it back:
	// down-then-up, via Revive.
	if _, err := o.Revive(ctx, "app", "main", "app-main"); err != nil {
		t.Fatalf("explicit Revive after stop: %v", err)
	}
	if rec, err := st.Get("app-main"); err != nil || rec.State != store.StateLive {
		t.Fatalf("state = %q (err %v), want live after an explicit revival", rec.State, err)
	}
}
