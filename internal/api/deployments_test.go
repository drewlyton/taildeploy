package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/drewlyton/taildeploy/internal/projects"
	"github.com/drewlyton/taildeploy/internal/store"
)

// TestCreateDeploymentIsAsync pins the load-bearing async-create invariant: the
// 201 (state "building") is written while the build is still in flight. If the
// handler called upFn synchronously instead of dispatching it, this test would
// time out and fail.
func TestCreateDeploymentIsAsync(t *testing.T) {
	gitAvailable(t)
	at := newTestAPI(t, nil)
	addProject(t, at, processProject(newSourceRepo(t, t.TempDir())))

	upEntered := make(chan struct{}, 1)
	upRelease := make(chan struct{})
	upDone := make(chan struct{})
	at.a.upFn = func(ctx context.Context, project, ref, name string) (store.Deployment, error) {
		upEntered <- struct{}{}
		<-upRelease
		close(upDone)
		return store.Deployment{Name: name, State: store.StateLive}, nil
	}

	req := httptest.NewRequest("POST", "/deployments", strings.NewReader(`{"project":"app","branch":"main"}`))
	rr, ok := serveWithTimeout(t, at.a.Handler(), req, 2*time.Second)
	if !ok {
		t.Fatal("POST /deployments blocked on the build; create is not async")
	}
	if rr.Code != http.StatusCreated {
		t.Fatalf("status = %d, want 201", rr.Code)
	}

	var got struct {
		State string `json:"state"`
	}
	decodeJSON(t, rr, &got)
	if got.State != "building" {
		t.Fatalf("state = %q, want building", got.State)
	}

	// The build has entered Up and is still blocked: the 201 already arrived.
	select {
	case <-upEntered:
	case <-time.After(2 * time.Second):
		t.Fatal("build did not start after the response returned")
	}
	select {
	case <-upDone:
		t.Fatal("build finished before it was released")
	default:
	}

	close(upRelease)
	<-upDone
}

func TestCreateDeploymentSyncSteps(t *testing.T) {
	gitAvailable(t)
	// A one-port block, so the "one pre-allocated port" assertion stays exact.
	at := newTestAPI(t, func(o *Options) { o.Config.PortBlock = 1 })
	repoURL := newSourceRepo(t, t.TempDir())
	addProject(t, at, processProject(repoURL))
	// The build is dispatched but not part of the assertion; stub it out.
	at.a.upFn = func(ctx context.Context, project, ref, name string) (store.Deployment, error) {
		return store.Deployment{Name: name, State: store.StateLive}, nil
	}

	rr := doRequest(t, at.a.Handler(), "POST", "/deployments", `{"project":"app","branch":"main"}`, nil)
	if rr.Code != http.StatusCreated {
		t.Fatalf("status = %d, want 201; body %s", rr.Code, rr.Body.String())
	}

	var got deploymentJSON
	decodeJSON(t, rr, &got)
	if got.Name != "app" {
		t.Errorf("name = %q, want derived app (project alone on the default branch)", got.Name)
	}
	if got.Project != "app" || got.Ref != "main" || got.State != "building" {
		t.Errorf("record = %+v, want project app ref main state building", got)
	}
	if got.Commit == "" {
		t.Error("commit empty; the ref must be resolved synchronously")
	}
	if len(got.Ports) != 1 {
		t.Errorf("ports = %v, want one pre-allocated port", got.Ports)
	}
	if !got.Tracked {
		t.Error("tracked = false, want true for a non-empty ref")
	}
	if got.Tag != "tag:preview" {
		t.Errorf("tag = %q, want tag:preview", got.Tag)
	}
	if got.BuiltAt != "" {
		t.Errorf("built_at = %q, want empty before the build", got.BuiltAt)
	}
	if got.CreatedAt == "" || got.UpdatedAt == "" {
		t.Errorf("created_at/updated_at empty: %+v", got)
	}

	// The building record is persisted.
	rec, err := at.st.Get("app")
	if err != nil {
		t.Fatal(err)
	}
	if rec.State != store.StateBuilding {
		t.Errorf("stored state = %q, want building", rec.State)
	}
}

func TestCreateDeploymentNameOverride(t *testing.T) {
	gitAvailable(t)
	at := newTestAPI(t, nil)
	addProject(t, at, processProject(newSourceRepo(t, t.TempDir())))
	at.a.upFn = func(ctx context.Context, project, ref, name string) (store.Deployment, error) {
		return store.Deployment{Name: name}, nil
	}

	rr := doRequest(t, at.a.Handler(), "POST", "/deployments", `{"project":"app","branch":"main","name":"custom"}`, nil)
	if rr.Code != http.StatusCreated {
		t.Fatalf("status = %d, want 201; body %s", rr.Code, rr.Body.String())
	}
	var got deploymentJSON
	decodeJSON(t, rr, &got)
	if got.Name != "custom" {
		t.Fatalf("name = %q, want custom", got.Name)
	}
}

func TestCreateCarriesRequestScriptsAndEphemeral(t *testing.T) {
	gitAvailable(t)
	at := newTestAPI(t, nil)
	addProject(t, at, processProject(newSourceRepo(t, t.TempDir())))
	at.a.upFn = func(ctx context.Context, project, ref, name string) (store.Deployment, error) {
		return store.Deployment{Name: name}, nil
	}

	body := `{"project":"app","branch":"main","ephemeral":false,` +
		`"build":{"command":["npm","ci"],"output":""},` +
		`"run":{"command":["node","server.mjs"],"ports":1,"health":"/"}}`
	rr := doRequest(t, at.a.Handler(), "POST", "/deployments", body, nil)
	if rr.Code != http.StatusCreated {
		t.Fatalf("status = %d, want 201; body %s", rr.Code, rr.Body.String())
	}

	var got deploymentJSON
	decodeJSON(t, rr, &got)
	if got.Ephemeral {
		t.Error("ephemeral = true, want the requested false")
	}
	if !equalStrings(got.Run.Command, []string{"node", "server.mjs"}) || got.Run.Health != "/" {
		t.Errorf("run = %+v, want the request's command and health", got.Run)
	}
	if !equalStrings(got.Build.Command, []string{"npm", "ci"}) {
		t.Errorf("build = %+v, want the request's command", got.Build)
	}

	rec, err := at.st.Get("app")
	if err != nil {
		t.Fatal(err)
	}
	if rec.Ephemeral || !equalStrings(rec.Run.Command, []string{"node", "server.mjs"}) {
		t.Errorf("persisted record = %+v, want the request's scripts and ephemeral", rec)
	}
}

func TestCreateDeploymentValidationAndErrors(t *testing.T) {
	// Cases that need a real project (ref resolution).
	gitAvailable(t)

	newAPI := func(t *testing.T, projectList []projects.Project) *apiTest {
		t.Helper()
		at := newTestAPI(t, nil)
		for _, r := range projectList {
			addProject(t, at, r)
		}
		at.a.upFn = func(ctx context.Context, project, ref, name string) (store.Deployment, error) {
			return store.Deployment{Name: name}, nil
		}
		return at
	}

	repoURL := newSourceRepo(t, t.TempDir())
	noCommandProject := projects.Project{Name: "blank", URL: repoURL}
	process := processProject(repoURL)

	tests := []struct {
		name       string
		projects   []projects.Project
		body       string
		wantStatus int
		wantCode   string
	}{
		{"malformed JSON", []projects.Project{process}, `{"project":`, http.StatusBadRequest, "bad_request"},
		{"missing project", []projects.Project{process}, `{"branch":"main"}`, http.StatusBadRequest, "bad_request"},
		{"unknown project", []projects.Project{process}, `{"project":"nope","branch":"main"}`, http.StatusNotFound, "not_found"},
		{"unknown branch", []projects.Project{process}, `{"project":"app","branch":"does-not-exist"}`, http.StatusUnprocessableEntity, "invalid"},
		{"project with no run command", []projects.Project{noCommandProject}, `{"project":"blank","branch":"main"}`, http.StatusUnprocessableEntity, "invalid"},
		{"reserved name", []projects.Project{process}, `{"project":"app","branch":"main","name":"ui"}`, http.StatusUnprocessableEntity, "invalid"},
		{"unclean name", []projects.Project{process}, `{"project":"app","branch":"main","name":"Bad Name"}`, http.StatusUnprocessableEntity, "invalid"},
		{"relative run.command[0]", []projects.Project{process}, `{"project":"app","branch":"main","run":{"command":["../devcontrol"],"ports":1}}`, http.StatusUnprocessableEntity, "invalid"},
		{"illegal run.env key", []projects.Project{process}, `{"project":"app","branch":"main","run":{"command":["npm","start"],"ports":1,"env":{"1bad":"x"}}}`, http.StatusUnprocessableEntity, "invalid"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			at := newAPI(t, tc.projects)
			rr := doRequest(t, at.a.Handler(), "POST", "/deployments", tc.body, nil)
			if rr.Code != tc.wantStatus {
				t.Fatalf("status = %d, want %d; body %s", rr.Code, tc.wantStatus, rr.Body.String())
			}
			assertErrorCode(t, rr, tc.wantCode)
		})
	}

	t.Run("a placeholder-led command is accepted", func(t *testing.T) {
		at := newAPI(t, []projects.Project{process})
		rr := doRequest(t, at.a.Handler(), "POST", "/deployments", `{"project":"app","branch":"main","run":{"command":["${RELEASE}/devcontrol"],"ports":1}}`, nil)
		if rr.Code != http.StatusCreated {
			t.Fatalf("status = %d, want 201; body %s", rr.Code, rr.Body.String())
		}
	})

	t.Run("name in use", func(t *testing.T) {
		at := newAPI(t, []projects.Project{process})
		seedRecord(t, at.st, liveProcessRecord("app"))
		rr := doRequest(t, at.a.Handler(), "POST", "/deployments", `{"project":"app"}`, nil)
		if rr.Code != http.StatusConflict {
			t.Fatalf("status = %d, want 409", rr.Code)
		}
		assertErrorCode(t, rr, "conflict")
	})
}

func TestCreateDeploymentNoPorts(t *testing.T) {
	gitAvailable(t)
	at := newTestAPI(t, nil)
	addProject(t, at, processProject(newSourceRepo(t, t.TempDir())))
	at.a.upFn = func(ctx context.Context, project, ref, name string) (store.Deployment, error) {
		return store.Deployment{Name: name}, nil
	}

	// Exhaust the port database so no 1-port block exists. The allocator
	// re-reads ports.json on every Block, so writing it now takes effect.
	all := make([]int, 0, 65535-20000+1)
	for p := 20000; p <= 65535; p++ {
		all = append(all, p)
	}
	data, err := json.Marshal(map[string][]int{"exhaust": all})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(at.stateDir, "ports.json"), data, 0o644); err != nil {
		t.Fatal(err)
	}

	rr := doRequest(t, at.a.Handler(), "POST", "/deployments", `{"project":"app","branch":"main"}`, nil)
	if rr.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503; body %s", rr.Code, rr.Body.String())
	}
	assertErrorCode(t, rr, "no_ports")
}

// TestRedeployIsAsync pins the redeploy contract: the handler atomically
// re-enters building (clearing the error) and dispatches the rebuild without
// blocking the response. The in-fn guard for conflicting states is pinned
// separately by TestRedeployRejectsConflictingStates.
func TestRedeployIsAsync(t *testing.T) {
	at := newTestAPI(t, nil)
	rec := liveProcessRecord("app-main")
	rec.Error = "a previous failure"
	seedRecord(t, at.st, rec)

	entered := make(chan struct{}, 1)
	release := make(chan struct{})
	done := make(chan struct{})
	at.a.redeployFn = func(ctx context.Context, name string) (store.Deployment, error) {
		entered <- struct{}{}
		<-release
		close(done)
		return store.Deployment{Name: name, State: store.StateLive}, nil
	}

	req := httptest.NewRequest("POST", "/deployments/app-main/redeploy", nil)
	rr, ok := serveWithTimeout(t, at.a.Handler(), req, 2*time.Second)
	if !ok {
		t.Fatal("POST redeploy blocked on the rebuild; redeploy is not async")
	}
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rr.Code)
	}
	var got deploymentJSON
	decodeJSON(t, rr, &got)
	if got.State != "building" || got.Error != "" {
		t.Fatalf("record = %+v, want state building and error cleared", got)
	}

	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		t.Fatal("redeploy job did not start after the response returned")
	}
	close(release)
	<-done
}

func TestRedeployRejectsConflictingStates(t *testing.T) {
	setup := func(t *testing.T, state store.State) *apiTest {
		t.Helper()
		at := newTestAPI(t, nil)
		rec := liveProcessRecord("app-main")
		rec.State = state
		seedRecord(t, at.st, rec)
		return at
	}

	for _, state := range []store.State{store.StateBuilding, store.StateStarting, store.StateStopped} {
		t.Run(string(state), func(t *testing.T) {
			at := setup(t, state)
			rr := doRequest(t, at.a.Handler(), "POST", "/deployments/app-main/redeploy", "", nil)
			if rr.Code != http.StatusConflict {
				t.Fatalf("status = %d, want 409", rr.Code)
			}
			assertErrorCode(t, rr, "conflict")

			// The record must be untouched: the Update fn rejected before
			// writing.
			rec, err := at.st.Get("app-main")
			if err != nil {
				t.Fatal(err)
			}
			if rec.State != state {
				t.Fatalf("state after rejected redeploy = %q, want unchanged %q", rec.State, state)
			}
		})
	}
}

func TestRedeployMissing(t *testing.T) {
	t.Run("missing", func(t *testing.T) {
		at := newTestAPI(t, nil)
		rr := doRequest(t, at.a.Handler(), "POST", "/deployments/nope/redeploy", "", nil)
		if rr.Code != http.StatusNotFound {
			t.Fatalf("status = %d, want 404", rr.Code)
		}
		assertErrorCode(t, rr, "not_found")
	})
}

// TestRedeployStopTerminalAuthority pins the terminal-state invariant through
// the API seam: a stop that lands while a redeploy is in flight must win; the
// record ends stopped, never revived by the deferred rebuild.
func TestRedeployStopTerminalAuthority(t *testing.T) {
	at := newTestAPI(t, nil)
	seedRecord(t, at.st, liveProcessRecord("app-main"))

	entered := make(chan struct{}, 1)
	release := make(chan struct{})
	done := make(chan struct{})
	at.a.redeployFn = func(ctx context.Context, name string) (store.Deployment, error) {
		entered <- struct{}{}
		<-release
		defer close(done)
		// The real orchestrator reads the record again: it is now stopped, so
		// Redeploy must refuse rather than revive it.
		return at.a.orch.Redeploy(ctx, name)
	}

	rr := doRequest(t, at.a.Handler(), "POST", "/deployments/app-main/redeploy", "", nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("redeploy status = %d, want 200", rr.Code)
	}

	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		t.Fatal("redeploy job did not enter")
	}

	// Stop lands while the redeem job is blocked (still "building").
	rrStop := doRequest(t, at.a.Handler(), "POST", "/deployments/app-main/stop", "", nil)
	if rrStop.Code != http.StatusOK {
		t.Fatalf("stop status = %d, want 200", rrStop.Code)
	}

	close(release)
	<-done

	rec, err := at.st.Get("app-main")
	if err != nil {
		t.Fatal(err)
	}
	if rec.State != store.StateStopped {
		t.Fatalf("final state = %q, want stopped: a stop must never be reversed by an in-flight redeploy", rec.State)
	}
}

func TestStopIsIdempotent(t *testing.T) {
	at := newTestAPI(t, nil)
	seedRecord(t, at.st, liveProcessRecord("app-main"))

	rr := doRequest(t, at.a.Handler(), "POST", "/deployments/app-main/stop", "", nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body %s", rr.Code, rr.Body.String())
	}
	var got deploymentJSON
	decodeJSON(t, rr, &got)
	if got.State != "stopped" {
		t.Fatalf("state = %q, want stopped", got.State)
	}

	// A second stop on an already-stopped record is still 200.
	rr2 := doRequest(t, at.a.Handler(), "POST", "/deployments/app-main/stop", "", nil)
	if rr2.Code != http.StatusOK {
		t.Fatalf("second stop status = %d, want 200", rr2.Code)
	}

	rr = doRequest(t, at.a.Handler(), "POST", "/deployments/nope/stop", "", nil)
	if rr.Code != http.StatusNotFound {
		t.Fatalf("missing stop status = %d, want 404", rr.Code)
	}
	assertErrorCode(t, rr, "not_found")
}

func TestRestart(t *testing.T) {
	t.Run("live process restarts", func(t *testing.T) {
		at := newTestAPI(t, nil)
		seedRecord(t, at.st, liveProcessRecord("app-main"))

		rr := doRequest(t, at.a.Handler(), "POST", "/deployments/app-main/restart", "", nil)
		if rr.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200; body %s", rr.Code, rr.Body.String())
		}
		if want := []string{"taildeploy-app-main-app"}; !equalStrings(at.units.restartedUnits(), want) {
			t.Errorf("restarted = %v, want %v", at.units.restartedUnits(), want)
		}
	})

	t.Run("stopped is conflict", func(t *testing.T) {
		at := newTestAPI(t, nil)
		rec := liveProcessRecord("app-main")
		rec.State = store.StateStopped
		seedRecord(t, at.st, rec)
		rr := doRequest(t, at.a.Handler(), "POST", "/deployments/app-main/restart", "", nil)
		if rr.Code != http.StatusConflict {
			t.Fatalf("status = %d, want 409", rr.Code)
		}
		assertErrorCode(t, rr, "conflict")
		if got := at.units.restartedUnits(); len(got) != 0 {
			t.Fatalf("restart called on a stopped record: %v", got)
		}
	})

	t.Run("missing is not found", func(t *testing.T) {
		at := newTestAPI(t, nil)
		rr := doRequest(t, at.a.Handler(), "POST", "/deployments/nope/restart", "", nil)
		if rr.Code != http.StatusNotFound {
			t.Fatalf("status = %d, want 404", rr.Code)
		}
		assertErrorCode(t, rr, "not_found")
	})
}

// TestDeleteRemovesRecordAndPublishesRemoved pins invariant 7: after DELETE the
// record is gone, a removed event was published, and the body is empty.
func TestDeleteRemovesRecordAndPublishesRemoved(t *testing.T) {
	at := newTestAPI(t, nil)
	seedRecord(t, at.st, liveProcessRecord("app-main"))

	ch, cancel := at.hub.Subscribe()
	defer cancel()

	rr := doRequest(t, at.a.Handler(), "DELETE", "/deployments/app-main", "", nil)
	if rr.Code != http.StatusNoContent {
		t.Fatalf("status = %d, want 204", rr.Code)
	}
	if rr.Body.Len() != 0 {
		t.Fatalf("body = %q, want empty", rr.Body.String())
	}

	if _, err := at.st.Get("app-main"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("Get after delete = %v, want ErrNotFound", err)
	}

	select {
	case e := <-ch:
		if e.Type != "removed" || e.RemovedName != "app-main" {
			t.Fatalf("event = %+v, want removed app-main", e)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("no removed event published after DELETE")
	}
}

func TestDeleteMissingIsNotFound(t *testing.T) {
	at := newTestAPI(t, nil)
	rr := doRequest(t, at.a.Handler(), "DELETE", "/deployments/nope", "", nil)
	if rr.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", rr.Code)
	}
	assertErrorCode(t, rr, "not_found")
}

func equalStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func equalInts(a, b []int) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// TestResumeIsAsync pins the resume contract: the handler atomically claims a
// stopped record (moving it to building, the state the dispatched build starts
// from) and answers before the rebuild finishes. The claim leaves the node, the
// URL, and the port block untouched, so the URL the UI is showing does not
// change under it.
func TestResumeIsAsync(t *testing.T) {
	at := newTestAPI(t, nil)
	rec := liveProcessRecord("app-main")
	rec.State = store.StateStopped
	seedRecord(t, at.st, rec)

	entered := make(chan struct{}, 1)
	release := make(chan struct{})
	done := make(chan struct{})
	at.a.resumeFn = func(ctx context.Context, name string) (store.Deployment, error) {
		entered <- struct{}{}
		<-release
		close(done)
		return store.Deployment{Name: name, State: store.StateLive}, nil
	}

	req := httptest.NewRequest("POST", "/deployments/app-main/resume", nil)
	rr, ok := serveWithTimeout(t, at.a.Handler(), req, 2*time.Second)
	if !ok {
		t.Fatal("POST resume blocked on the rebuild; resume is not async")
	}
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rr.Code)
	}
	var got deploymentJSON
	decodeJSON(t, rr, &got)
	if got.State != "building" {
		t.Fatalf("state = %q, want building (the claim)", got.State)
	}
	if got.URL != rec.URL {
		t.Errorf("URL = %q, want the stored %q: resuming must not change the URL", got.URL, rec.URL)
	}
	if !equalInts(got.Ports, rec.Ports) {
		t.Errorf("ports = %v, want the stored %v", got.Ports, rec.Ports)
	}

	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		t.Fatal("resume job did not start after the response returned")
	}
	close(release)
	<-done
}

// TestResumeEmitsExactlyOneBuildingTransition pins the SSE side of the claim:
// BeginResume is the state writer, so it publishes the building transition, and
// the handler must not publish a second one. A duplicate makes the UI refetch
// twice; a missing one leaves the list on stopped until its next poll.
func TestResumeEmitsExactlyOneBuildingTransition(t *testing.T) {
	at := newTestAPI(t, nil)
	rec := liveProcessRecord("app-main")
	rec.State = store.StateStopped
	seedRecord(t, at.st, rec)

	ch, cancel := at.hub.Subscribe()
	defer cancel()

	// The continuation is stubbed, so the only transition in play is the claim's.
	at.a.resumeFn = func(ctx context.Context, name string) (store.Deployment, error) {
		return store.Deployment{Name: name, State: store.StateLive}, nil
	}

	rr := doRequest(t, at.a.Handler(), "POST", "/deployments/app-main/resume", "", nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rr.Code)
	}

	building, other := 0, 0
	deadline := time.After(500 * time.Millisecond)
drain:
	for {
		select {
		case e := <-ch:
			switch {
			case e.Type == "transition" && e.Transition != nil &&
				e.Transition.Name == "app-main" && e.Transition.State == "building":
				building++
			default:
				other++
			}
		case <-deadline:
			break drain
		}
	}
	if building != 1 || other != 0 {
		t.Fatalf("published %d building and %d other events, want exactly one building transition", building, other)
	}
}

// TestResumeRejectsNonStopped pins the guard at the API: only a stopped
// deployment is resumable. A live or in-flight one is a 409 and nothing is
// dispatched, so resume can never be a back door to restarting a live
// deployment.
func TestResumeRejectsNonStopped(t *testing.T) {
	for _, state := range []store.State{store.StateLive, store.StateFailed, store.StateBuilding, store.StateStarting} {
		t.Run(string(state), func(t *testing.T) {
			at := newTestAPI(t, nil)
			rec := liveProcessRecord("app-main")
			rec.State = state
			seedRecord(t, at.st, rec)

			dispatched := false
			at.a.resumeFn = func(ctx context.Context, name string) (store.Deployment, error) {
				dispatched = true
				return store.Deployment{}, nil
			}

			rr := doRequest(t, at.a.Handler(), "POST", "/deployments/app-main/resume", "", nil)
			if rr.Code != http.StatusConflict {
				t.Fatalf("status = %d, want 409; body %s", rr.Code, rr.Body.String())
			}
			assertErrorCode(t, rr, "conflict")

			cur, err := at.st.Get("app-main")
			if err != nil {
				t.Fatal(err)
			}
			if cur.State != state {
				t.Errorf("state after rejected resume = %q, want unchanged %q", cur.State, state)
			}
			if dispatched {
				t.Error("a rejected resume dispatched a build")
			}
		})
	}
}

func TestResumeMissing(t *testing.T) {
	at := newTestAPI(t, nil)
	rr := doRequest(t, at.a.Handler(), "POST", "/deployments/nope/resume", "", nil)
	if rr.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", rr.Code)
	}
	assertErrorCode(t, rr, "not_found")
}

// TestResumeKeepsURLAndPortBlock drives a real resume through the API and the
// orchestrator over a real (temporary) source project: a stopped deployment ends
// live again at the same URL and the same persisted block, with no
// delete-and-recreate. It is the acceptance criterion at the API boundary; the
// node state directory reuse that makes the URL stable is pinned in
// internal/reconcile.
func TestResumeKeepsURLAndPortBlock(t *testing.T) {
	gitAvailable(t)
	at := newTestAPI(t, nil)
	addProject(t, at, processProject(newSourceRepo(t, t.TempDir())))
	// No configured tag, so the fake node's ready line (which carries no tags)
	// passes CheckTag; tag behaviour is not what this test is about.
	at.cfg.Tag = ""
	t.Cleanup(at.units.closeAll)

	block, err := at.pa.Block("app-main", 1)
	if err != nil {
		t.Fatal(err)
	}
	rec := liveProcessRecord("app-main")
	rec.State = store.StateStopped
	rec.URL = "https://app-main.ts.net" // the URL the fake node reports for this name
	rec.Ports = block
	seedRecord(t, at.st, rec)

	done := make(chan struct{})
	at.a.resumeFn = func(ctx context.Context, name string) (store.Deployment, error) {
		defer close(done)
		return at.a.orch.Resume(ctx, name)
	}

	rr := doRequest(t, at.a.Handler(), "POST", "/deployments/app-main/resume", "", nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body %s", rr.Code, rr.Body.String())
	}
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("resume job did not finish")
	}

	got, err := at.st.Get("app-main")
	if err != nil {
		t.Fatal(err)
	}
	if got.State != store.StateLive {
		t.Fatalf("state = %q, want live; error %q", got.State, got.Error)
	}
	if got.URL != rec.URL {
		t.Errorf("URL = %q, want unchanged %q", got.URL, rec.URL)
	}
	if !equalInts(got.Ports, block) {
		t.Errorf("ports = %v, want the persisted block %v", got.Ports, block)
	}
	if got.CreatedAt.IsZero() {
		t.Error("created_at lost on resume; the record must be updated, not recreated")
	}
}
