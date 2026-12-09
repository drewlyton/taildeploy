package reconcile

import (
	"context"
	"reflect"
	"testing"
	"time"

	"github.com/drewlyton/taildeploy/internal/config"
	"github.com/drewlyton/taildeploy/internal/projects"
	"github.com/drewlyton/taildeploy/internal/spec"
	"github.com/drewlyton/taildeploy/internal/store"
)

// recoverFixture builds an orchestrator over a real (temporary) source project and
// the injectable fakes, plus the project's HEAD so a test can seed a record that
// matches what up will resolve.
func recoverFixture(t *testing.T, project projects.Project) (*Orchestrator, *store.Store, *fakeUnits, *fakeNodes, string, string) {
	t.Helper()
	gitAvailable(t)
	stateDir := t.TempDir()
	repoURL := newSourceRepo(t, t.TempDir())
	project.URL = repoURL
	cfg := &config.Config{StateDir: stateDir}
	u := newFakeUnits()
	t.Cleanup(u.closeAll)
	n := &fakeNodes{active: true, urls: []string{"https://app-main.tail1234.ts.net"}}
	o, st, _ := newTestOrchestrator(t, cfg, u, n, project)
	return o, st, u, n, repoURL, runGit(t, repoURL, "rev-parse", "HEAD")
}

func appUnit(name string) string { return "taildeploy-" + name + "-app" }

// seedRecord writes a deployment record directly, as a prior process would
// have left it.
func seedRecord(t *testing.T, st *store.Store, d store.Deployment) {
	t.Helper()
	if d.CreatedAt.IsZero() {
		d.CreatedAt = time.Now()
	}
	if d.UpdatedAt.IsZero() {
		d.UpdatedAt = time.Now()
	}
	if err := st.Put(d); err != nil {
		t.Fatalf("seed %s: %v", d.Name, err)
	}
}

// trackedRecord is a minimal process record: build/run set in the record (so up
// uses them, not config), tracked, with a URL and port block from a previous
// release.
func trackedRecord(name, commit string, state store.State) store.Deployment {
	return store.Deployment{
		Name:    name,
		Project: "app",
		Ref:     "main",
		Commit:  commit,
		State:   state,
		Tracked: true,
		Build:   spec.Build{},
		Run:     spec.Run{Command: []string{"true"}, Ports: 1},
		URL:     "https://app-main.tail1234.ts.net",
		Ports:   []int{32100},
	}
}

// TestRecoverNeverRevivesTerminalStates pins docs/07 invariant 2 for recovery:
// a stopped or failed record is untouched, even when its app unit is somehow
// still active. Removing the terminal guard makes recovery fall through to the
// in-flight branch and start the deployment again, which this test catches.
func TestRecoverNeverRevivesTerminalStates(t *testing.T) {
	ctx := context.Background()
	o, st, u, n, _, commit := recoverFixture(t, processProject(""))

	for _, state := range []store.State{store.StateStopped, store.StateFailed} {
		name := "app-" + string(state)
		rec := trackedRecord(name, commit, state)
		seedRecord(t, st, rec)
		// The unit is active, the adversarial case for the guard.
		u.activeUnits[appUnit(name)] = true
	}

	if err := o.Recover(ctx); err != nil {
		t.Fatalf("Recover: %v", err)
	}

	if len(u.runAppCalls) != 0 {
		t.Errorf("RunApp called %d times, want 0: recovery must not revive a terminal deployment", len(u.runAppCalls))
	}
	if n.upCalls != 0 {
		t.Errorf("nodes.Up called %d times, want 0", n.upCalls)
	}
	for _, state := range []store.State{store.StateStopped, store.StateFailed} {
		name := "app-" + string(state)
		got, err := st.Get(name)
		if err != nil {
			t.Fatal(err)
		}
		if got.State != state {
			t.Errorf("%s state = %q, want unchanged %q", name, got.State, state)
		}
	}
}

// TestRecoverStartsLiveWithInactiveApp pins the first clause of invariant 7:
// everything that should be running is started. A live record whose unit is not
// active is brought up from the record. Removing the start makes it stay
// live-but-dead, which this test catches.
func TestRecoverStartsLiveWithInactiveApp(t *testing.T) {
	ctx := context.Background()
	o, st, u, _, _, commit := recoverFixture(t, processProject(""))

	seedRecord(t, st, trackedRecord("app-main", commit, store.StateLive))
	// the app unit is not active

	if err := o.Recover(ctx); err != nil {
		t.Fatalf("Recover: %v", err)
	}

	if len(u.runAppCalls) != 1 {
		t.Fatalf("RunApp called %d times, want 1 (the live deployment must be started)", len(u.runAppCalls))
	}
	got, err := st.Get("app-main")
	if err != nil {
		t.Fatal(err)
	}
	if got.State != store.StateLive {
		t.Errorf("state = %q, want %q", got.State, store.StateLive)
	}
}

// TestRecoverLeavesActiveLiveAlone pins the convergence side of invariant 7: a
// live deployment that is actually active is left untouched (no rebuild, no
// node churn, no app restart). Removing the active check makes recovery always
// re-up, which this test catches.
func TestRecoverLeavesActiveLiveAlone(t *testing.T) {
	ctx := context.Background()
	o, st, u, n, _, commit := recoverFixture(t, processProject(""))

	seedRecord(t, st, trackedRecord("app-main", commit, store.StateLive))
	u.activeUnits[appUnit("app-main")] = true

	if err := o.Recover(ctx); err != nil {
		t.Fatalf("Recover: %v", err)
	}

	if len(u.runAppCalls) != 0 {
		t.Errorf("RunApp called %d times, want 0: an active live deployment must be left alone", len(u.runAppCalls))
	}
	if n.upCalls != 0 {
		t.Errorf("nodes.Up called %d times, want 0", n.upCalls)
	}
	got, err := st.Get("app-main")
	if err != nil {
		t.Fatal(err)
	}
	if got.State != store.StateLive {
		t.Errorf("state = %q, want unchanged live", got.State)
	}
}

// TestRecoverMarksStaleInFlightStopped pins the second clause of invariant 7:
// anything not actually active is marked stopped. A building/starting record
// with no active app is a dead operation; it becomes stopped, its leftover
// units are stopped, and nothing is started. Removing the mark makes the record
// stay building/starting, which this test catches.
func TestRecoverMarksStaleInFlightStopped(t *testing.T) {
	ctx := context.Background()
	o, st, u, n, _, commit := recoverFixture(t, processProject(""))

	for _, state := range []store.State{store.StateBuilding, store.StateStarting} {
		seedRecord(t, st, trackedRecord("app-"+string(state), commit, state))
	}

	var transitions []store.State
	o.onTransition = func(d store.Deployment) { transitions = append(transitions, d.State) }

	if err := o.Recover(ctx); err != nil {
		t.Fatalf("Recover: %v", err)
	}

	if len(u.runAppCalls) != 0 {
		t.Errorf("RunApp called %d times, want 0: a dead operation must not be started", len(u.runAppCalls))
	}
	for _, state := range []store.State{store.StateBuilding, store.StateStarting} {
		name := "app-" + string(state)
		got, err := st.Get(name)
		if err != nil {
			t.Fatal(err)
		}
		if got.State != store.StateStopped {
			t.Errorf("%s state = %q, want %q (not actually active)", name, got.State, store.StateStopped)
		}
	}
	// Each stale record stops its leftover app and node units.
	if n.downCalls != 2 {
		t.Errorf("nodes.Down called %d times, want 2 (one per stale record)", n.downCalls)
	}
	// Each write publishes its transition so the UI converges.
	if len(transitions) != 2 {
		t.Errorf("transitions = %v, want two stopped events", transitions)
	}
	for _, s := range transitions {
		if s != store.StateStopped {
			t.Errorf("transition state = %q, want %q", s, store.StateStopped)
		}
	}
}

// TestRecoverResumesActiveInFlight pins the mid-swap decision: a building or
// starting record whose app unit IS active is converged to the ref rather than
// relabelled, because the active process may belong to the previous release the
// record no longer describes.
func TestRecoverResumesActiveInFlight(t *testing.T) {
	ctx := context.Background()
	o, st, u, _, _, commit := recoverFixture(t, processProject(""))

	seedRecord(t, st, trackedRecord("app-main", commit, store.StateStarting))
	u.activeUnits[appUnit("app-main")] = true

	if err := o.Recover(ctx); err != nil {
		t.Fatalf("Recover: %v", err)
	}

	if len(u.runAppCalls) != 1 {
		t.Fatalf("RunApp called %d times, want 1 (an active mid-flight record must be converged)", len(u.runAppCalls))
	}
	got, err := st.Get("app-main")
	if err != nil {
		t.Fatal(err)
	}
	if got.State != store.StateLive {
		t.Errorf("state = %q, want %q", got.State, store.StateLive)
	}
}

// TestRecoverUsesRecordScripts pins that recovery reads the deployment's own
// build/run from the record, not the project's configured fallback: the record is
// what a restart must reproduce.
func TestRecoverUsesRecordScripts(t *testing.T) {
	ctx := context.Background()
	project := processProject("")
	project.Run.Command = []string{"echo", "config-run"}
	o, st, u, _, _, commit := recoverFixture(t, project)

	rec := trackedRecord("app-main", commit, store.StateLive)
	rec.Run = spec.Run{Command: []string{"echo", "record-run"}, Ports: 1}
	seedRecord(t, st, rec)

	if err := o.Recover(ctx); err != nil {
		t.Fatalf("Recover: %v", err)
	}
	if len(u.runAppCalls) != 1 {
		t.Fatalf("RunApp calls = %d, want 1", len(u.runAppCalls))
	}
	if got := u.runAppCalls[0].Args; !reflect.DeepEqual(got, []string{"echo", "record-run"}) {
		t.Errorf("app args = %v, want the record's [echo record-run] (config must be ignored)", got)
	}
}

// TestRecoverUnknownProjectStops pins the fallback: a deployment whose project is no
// longer in the allowlist cannot be re-driven, so it is recorded stopped rather
// than left claiming to be running. Removing the branch makes up fail on an
// empty project URL and the record stay live, which this test catches.
func TestRecoverUnknownProjectStops(t *testing.T) {
	ctx := context.Background()
	stateDir := t.TempDir()
	cfg := &config.Config{StateDir: stateDir} // no projects configured
	u := newFakeUnits()
	defer u.closeAll()
	o, st, _ := newTestOrchestrator(t, cfg, u, &fakeNodes{active: true})

	rec := trackedRecord("app-main", "deadbeef", store.StateLive)
	rec.Project = "gone"
	seedRecord(t, st, rec)

	if err := o.Recover(ctx); err != nil {
		t.Fatalf("Recover: %v", err)
	}
	if len(u.runAppCalls) != 0 {
		t.Errorf("RunApp called %d times, want 0", len(u.runAppCalls))
	}
	got, err := st.Get("app-main")
	if err != nil {
		t.Fatal(err)
	}
	if got.State != store.StateStopped {
		t.Errorf("state = %q, want %q (project gone, so it cannot be running)", got.State, store.StateStopped)
	}
}

// TestRecoverRefusesPreRenameRecord pins the clean break: a record written
// before the Projects rename carries no project name (it named a "repo", a field
// this version does not read), and its release and log paths are keyed by the
// project name. Recovery must record it stopped, not silently re-drive it into
// builds//<commit>.
func TestRecoverRefusesPreRenameRecord(t *testing.T) {
	ctx := context.Background()
	stateDir := t.TempDir()
	cfg := &config.Config{StateDir: stateDir}
	u := newFakeUnits()
	defer u.closeAll()
	o, st, _ := newTestOrchestrator(t, cfg, u, &fakeNodes{active: true})

	rec := trackedRecord("app-main", "deadbeef", store.StateLive)
	rec.Project = "" // pre-rename: the field was "repo"
	rec.RepoURL = "https://example.invalid/app.git"
	seedRecord(t, st, rec)

	if err := o.Recover(ctx); err != nil {
		t.Fatalf("Recover: %v", err)
	}
	if len(u.runAppCalls) != 0 {
		t.Errorf("RunApp called %d times, want 0", len(u.runAppCalls))
	}
	got, err := st.Get("app-main")
	if err != nil {
		t.Fatal(err)
	}
	if got.State != store.StateStopped {
		t.Errorf("state = %q, want %q (a pre-rename record cannot be re-driven)", got.State, store.StateStopped)
	}
}

// TestRecoverUsesRecordedRepoURLWhenProjectRemoved pins the durable half of the
// config/project split: a record that carries its clone URL is re-driven even
// though the project is no longer in projects.json. Before RepoURL was persisted this
// case could only be recorded stopped.
func TestRecoverUsesRecordedRepoURLWhenProjectRemoved(t *testing.T) {
	ctx := context.Background()
	stateDir := t.TempDir()
	repoURL := newSourceRepo(t, t.TempDir())
	commit := runGit(t, repoURL, "rev-parse", "HEAD")

	cfg := &config.Config{StateDir: stateDir}
	u := newFakeUnits()
	defer u.closeAll()
	// active:false forces the live-but-inactive branch, so recovery actually
	// re-drives the deployment rather than leaving it alone.
	n := &fakeNodes{active: false, urls: []string{"https://app-main.tail1234.ts.net"}}
	o, st, _ := newTestOrchestrator(t, cfg, u, n) // no projects in projects.json

	rec := trackedRecord("app-main", "deadbeef", store.StateLive)
	rec.Project = "gone"
	rec.RepoURL = repoURL
	seedRecord(t, st, rec)

	if err := o.Recover(ctx); err != nil {
		t.Fatalf("Recover: %v", err)
	}
	got, err := st.Get("app-main")
	if err != nil {
		t.Fatal(err)
	}
	if got.State != store.StateLive {
		t.Errorf("state = %q, want live: a record with a URL is re-drivable without projects.json", got.State)
	}
	if got.Commit != commit {
		t.Errorf("commit = %s, want %s (resolved through the recorded URL)", got.Commit, commit)
	}
}
