package reconcile

import (
	"context"
	"testing"
	"time"

	"github.com/drewlyton/taildeploy/internal/config"
	"github.com/drewlyton/taildeploy/internal/projects"
	"github.com/drewlyton/taildeploy/internal/store"
)

// ttlFixture is recoverFixture with a pinned clock and an optional transition
// observer, for the TTL tests.
func ttlFixture(t *testing.T, now time.Time, onTransition func(store.Deployment)) (*Orchestrator, *store.Store, *fakeUnits, *fakeNodes, string) {
	t.Helper()
	gitAvailable(t)
	stateDir := t.TempDir()
	repoURL := newSourceRepo(t, t.TempDir())
	project := processProject(repoURL)
	cfg := &config.Config{StateDir: stateDir}
	u := newFakeUnits()
	t.Cleanup(u.closeAll)
	n := &fakeNodes{active: true, urls: []string{"https://app-main.tail1234.ts.net"}}
	o, st, _ := newTestOrchestratorOpts(t, cfg, u, n, []projects.Project{project}, func(opts *Options) {
		opts.Now = func() time.Time { return now }
		opts.OnTransition = onTransition
	})
	return o, st, u, n, runGit(t, repoURL, "rev-parse", "HEAD")
}

func temporaryRecord(name, commit string, state store.State, now time.Time, expired bool) store.Deployment {
	d := trackedRecord(name, commit, state)
	d.Temporary = true
	d.TTLDays = 7
	d.ExpiresAt = now.Add(time.Hour)
	if expired {
		d.ExpiresAt = now.Add(-time.Hour)
	}
	return d
}

// TestStopExpiredStopsAndKeepsTheRecord pins the TTL contract: an expired
// temporary deployment is stopped, its record/URL/port block/expiry survive
// exactly as an explicit stop leaves them, and a transition is emitted.
func TestStopExpiredStopsAndKeepsTheRecord(t *testing.T) {
	now := time.Date(2026, 1, 10, 12, 0, 0, 0, time.UTC)
	var events []store.Deployment
	o, st, u, n, commit := ttlFixture(t, now, func(d store.Deployment) { events = append(events, d) })

	rec := temporaryRecord("app-main", commit, store.StateLive, now, true)
	seedRecord(t, st, rec)
	u.activeUnits[appUnit("app-main")] = true // the app is actually running

	if err := o.StopExpired(context.Background(), "app-main"); err != nil {
		t.Fatalf("StopExpired: %v", err)
	}

	got, err := st.Get("app-main")
	if err != nil {
		t.Fatal(err)
	}
	if got.State != store.StateStopped {
		t.Fatalf("state = %q, want stopped", got.State)
	}
	if got.URL != rec.URL {
		t.Errorf("URL = %q, want the stored %q (expiry must not drop the URL)", got.URL, rec.URL)
	}
	if len(got.Ports) != 1 || got.Ports[0] != 32100 {
		t.Errorf("Ports = %v, want the stored block [32100]", got.Ports)
	}
	if !got.Temporary || got.TTLDays != 7 || !got.ExpiresAt.Equal(rec.ExpiresAt) {
		t.Errorf("expiry fields changed: Temporary=%v TTLDays=%d ExpiresAt=%v, want %v/%d/%v",
			got.Temporary, got.TTLDays, got.ExpiresAt, rec.Temporary, rec.TTLDays, rec.ExpiresAt)
	}
	if len(u.stopped) == 0 || u.stopped[0] != appUnit("app-main") {
		t.Errorf("stopped units = %v, want the application unit", u.stopped)
	}
	if n.downCalls == 0 {
		t.Error("the node was not stopped")
	}
	if len(events) != 1 || events[0].State != store.StateStopped {
		t.Errorf("transitions = %+v, want one stopped transition", events)
	}
}

// TestStopExpiredNoop pins that the TTL action does nothing unless the record
// is temporary, expired, and not already stopped, so a stale scheduled stop (a
// resume renewed the window, or the deployment was already taken down) is a
// no-op rather than a surprise stop.
func TestStopExpiredNoop(t *testing.T) {
	now := time.Date(2026, 1, 10, 12, 0, 0, 0, time.UTC)
	tests := []struct {
		name string
		d    store.Deployment
	}{
		{"persistent", trackedRecord("app-main", "c", store.StateLive)},
		{"temporary but not expired", temporaryRecord("app-main", "c", store.StateLive, now, false)},
		{"already stopped", temporaryRecord("app-main", "c", store.StateStopped, now, true)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			o, st, u, _, commit := ttlFixture(t, now, nil)
			tt.d.Commit = commit
			seedRecord(t, st, tt.d)
			if err := o.StopExpired(context.Background(), "app-main"); err != nil {
				t.Fatalf("StopExpired: %v", err)
			}
			if len(u.stopped) != 0 {
				t.Errorf("stopped units = %v, want none", u.stopped)
			}
			got, err := st.Get("app-main")
			if err != nil {
				t.Fatal(err)
			}
			if got.State != tt.d.State {
				t.Errorf("state = %q, want unchanged %q", got.State, tt.d.State)
			}
		})
	}
}

// TestStopExpiredMissingRecordIsNoop pins that a concurrent delete is not an
// error for a scheduled TTL stop.
func TestStopExpiredMissingRecordIsNoop(t *testing.T) {
	o, _, _, _, _ := ttlFixture(t, time.Now(), nil)
	if err := o.StopExpired(context.Background(), "gone"); err != nil {
		t.Fatalf("StopExpired on a missing record: %v", err)
	}
}

// TestResumeRevivesStoppedAndRenewsExpiry pins the redeployability the TTL
// requires: a stopped temporary deployment comes back through the same path,
// reusing its URL and port block, and its expiry is renewed from the recorded
// TTL so it does not expire again immediately.
func TestResumeRevivesStoppedAndRenewsExpiry(t *testing.T) {
	now := time.Date(2026, 1, 10, 12, 0, 0, 0, time.UTC)
	o, st, _, _, commit := ttlFixture(t, now, nil)

	rec := temporaryRecord("app-main", commit, store.StateStopped, now, true)
	seedRecord(t, st, rec)

	if _, err := o.BeginResume("app-main"); err != nil {
		t.Fatalf("BeginResume: %v", err)
	}
	got, err := o.Resume(context.Background(), "app-main")
	if err != nil {
		t.Fatalf("Resume: %v", err)
	}
	if got.State != store.StateLive {
		t.Fatalf("state = %q, want live", got.State)
	}
	if got.URL != rec.URL {
		t.Errorf("URL = %q, want the stored %q (resume reuses the node)", got.URL, rec.URL)
	}
	want := now.AddDate(0, 0, 7)
	if !got.ExpiresAt.Equal(want) {
		t.Errorf("ExpiresAt = %v, want a renewed %v", got.ExpiresAt, want)
	}
}

// TestRedeployOfAnExpiredTemporaryRenewsItsWindow pins that a deliberate start
// after the deadline renews the TTL, so a manual redeploy does not bring a
// deployment up only for the reaper to stop it on the next tick.
func TestRedeployOfAnExpiredTemporaryRenewsItsWindow(t *testing.T) {
	now := time.Date(2026, 1, 10, 12, 0, 0, 0, time.UTC)
	o, st, _, _, commit := ttlFixture(t, now, nil)
	seedRecord(t, st, temporaryRecord("app-main", commit, store.StateLive, now, true))

	got, err := o.Redeploy(context.Background(), "app-main")
	if err != nil {
		t.Fatalf("Redeploy: %v", err)
	}
	want := now.AddDate(0, 0, 7)
	if !got.ExpiresAt.Equal(want) {
		t.Errorf("ExpiresAt = %v, want a renewed %v", got.ExpiresAt, want)
	}
}

// TestConvergeStopsExpiredInsteadOfRebuilding pins that the poll does not fight
// the TTL: an expired temporary record is stopped, not rebuilt, even when its
// tracked ref has moved.
func TestConvergeStopsExpiredInsteadOfRebuilding(t *testing.T) {
	now := time.Date(2026, 1, 10, 12, 0, 0, 0, time.UTC)
	o, st, u, _, commit := ttlFixture(t, now, nil)
	seedRecord(t, st, temporaryRecord("app-main", commit, store.StateLive, now, true))

	if _, err := o.Converge(context.Background(), "app-main"); err != nil {
		t.Fatalf("Converge: %v", err)
	}
	if len(u.runAppCalls) != 0 {
		t.Errorf("RunApp called %d times, want 0: an expired deployment must not be rebuilt", len(u.runAppCalls))
	}
	got, err := st.Get("app-main")
	if err != nil {
		t.Fatal(err)
	}
	if got.State != store.StateStopped {
		t.Errorf("state = %q, want stopped", got.State)
	}
}

// TestRecoverTemporaryDoesNotSurviveAReboot pins the reboot half of the TTL: a
// temporary live record whose app unit is gone after a boot is stopped, not
// restarted, while a persistent one is brought back through the same path.
func TestRecoverTemporaryDoesNotSurviveAReboot(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 1, 10, 12, 0, 0, 0, time.UTC)
	o, st, _, _, commit := ttlFixture(t, now, nil)

	seedRecord(t, st, temporaryRecord("temp", commit, store.StateLive, now, false))
	seedRecord(t, st, trackedRecord("persist", commit, store.StateLive))
	// Neither unit is active: a reboot cleared the transient units.

	if err := o.Recover(ctx); err != nil {
		t.Fatalf("Recover: %v", err)
	}

	temp, err := st.Get("temp")
	if err != nil {
		t.Fatal(err)
	}
	if temp.State != store.StateStopped {
		t.Errorf("temporary state = %q, want stopped (a preview must not outlive a boot)", temp.State)
	}
	persist, err := st.Get("persist")
	if err != nil {
		t.Fatal(err)
	}
	if persist.State != store.StateLive {
		t.Errorf("persistent state = %q, want live (a persistent deployment comes back)", persist.State)
	}
}

// TestResumeFailureIsRecordedNotLeftBuilding pins that a resume whose ref can no
// longer be resolved ends failed, not stuck in the building state the API
// reserved before dispatching.
func TestResumeFailureIsRecordedNotLeftBuilding(t *testing.T) {
	now := time.Date(2026, 1, 10, 12, 0, 0, 0, time.UTC)
	o, st, _, _, _ := ttlFixture(t, now, nil)
	rec := trackedRecord("app-main", "deadbeef", store.StateStopped)
	rec.Ref = "does-not-exist"
	rec.Temporary = true
	rec.TTLDays = 7
	rec.ExpiresAt = now
	rec.UpdatedAt = now
	seedRecord(t, st, rec)

	if _, err := o.BeginResume("app-main"); err != nil {
		t.Fatalf("BeginResume: %v", err)
	}
	if _, err := o.Resume(context.Background(), "app-main"); err == nil {
		t.Fatal("Resume with an unresolvable ref: want an error")
	}
	got, err := st.Get("app-main")
	if err != nil {
		t.Fatal(err)
	}
	if got.State != store.StateFailed {
		t.Errorf("state = %q, want failed (a failed resume must be recorded, not left building)", got.State)
	}
	if got.Error == "" {
		t.Error("no error recorded on the failed record")
	}
}

// TestAnAutomaticStartDoesNotRenewAnExpiredWindow pins that only a deliberate
// start (a resume or a manual redeploy) renews a deadline that has passed. An
// automatic up leaves the deadline in the past, so the reaper stops the
// deployment on the next tick instead of the deadline being silently extended.
func TestAnAutomaticStartDoesNotRenewAnExpiredWindow(t *testing.T) {
	now := time.Date(2026, 1, 10, 12, 0, 0, 0, time.UTC)
	o, st, _, _, commit := ttlFixture(t, now, nil)
	project, ok := o.projects.Get("app")
	if !ok {
		t.Fatal("project app not configured")
	}
	rec := temporaryRecord("app-main", commit, store.StateLive, now, true)
	seedRecord(t, st, rec)

	if _, err := o.up(context.Background(), project, "main", "app-main", upRequest{}); err != nil {
		t.Fatalf("up: %v", err)
	}
	got, err := st.Get("app-main")
	if err != nil {
		t.Fatal(err)
	}
	if !got.ExpiresAt.Equal(rec.ExpiresAt) {
		t.Errorf("ExpiresAt = %v, want the unchanged past deadline %v", got.ExpiresAt, rec.ExpiresAt)
	}
	if !got.Expired(now) {
		t.Error("record is no longer expired; an automatic start must not renew the window")
	}
}
