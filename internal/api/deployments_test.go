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

	"github.com/drewlyton/taildeploy/internal/config"
	"github.com/drewlyton/taildeploy/internal/store"
)

// TestCreateDeploymentIsAsync pins the load-bearing async-create invariant: the
// 201 (state "building") is written while the build is still in flight. If the
// handler called upFn synchronously instead of dispatching it, this test would
// time out and fail.
func TestCreateDeploymentIsAsync(t *testing.T) {
	gitAvailable(t)
	at := newTestAPI(t, nil)
	at.cfg.Repos = []config.Repo{processRepo(newSourceRepo(t, t.TempDir()))}

	upEntered := make(chan struct{}, 1)
	upRelease := make(chan struct{})
	upDone := make(chan struct{})
	at.a.upFn = func(ctx context.Context, repo, ref, name string) (store.Deployment, error) {
		upEntered <- struct{}{}
		<-upRelease
		close(upDone)
		return store.Deployment{Name: name, State: store.StateLive}, nil
	}

	req := httptest.NewRequest("POST", "/deployments", strings.NewReader(`{"repo":"app","branch":"main"}`))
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
	at := newTestAPI(t, nil)
	repoURL := newSourceRepo(t, t.TempDir())
	at.cfg.Repos = []config.Repo{processRepo(repoURL)}
	// The build is dispatched but not part of the assertion; stub it out.
	at.a.upFn = func(ctx context.Context, repo, ref, name string) (store.Deployment, error) {
		return store.Deployment{Name: name, State: store.StateLive}, nil
	}

	rr := doRequest(t, at.a.Handler(), "POST", "/deployments", `{"repo":"app","branch":"main"}`, nil)
	if rr.Code != http.StatusCreated {
		t.Fatalf("status = %d, want 201; body %s", rr.Code, rr.Body.String())
	}

	var got deploymentJSON
	decodeJSON(t, rr, &got)
	if got.Name != "app" {
		t.Errorf("name = %q, want derived app (repo alone on the default branch)", got.Name)
	}
	if got.Repo != "app" || got.Ref != "main" || got.Kind != "process" || got.State != "building" {
		t.Errorf("record = %+v, want repo app ref main kind process state building", got)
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
	at.cfg.Repos = []config.Repo{processRepo(newSourceRepo(t, t.TempDir()))}
	at.a.upFn = func(ctx context.Context, repo, ref, name string) (store.Deployment, error) {
		return store.Deployment{Name: name}, nil
	}

	rr := doRequest(t, at.a.Handler(), "POST", "/deployments", `{"repo":"app","branch":"main","name":"custom"}`, nil)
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
	at.cfg.Repos = []config.Repo{processRepo(newSourceRepo(t, t.TempDir()))}
	at.a.upFn = func(ctx context.Context, repo, ref, name string) (store.Deployment, error) {
		return store.Deployment{Name: name}, nil
	}

	body := `{"repo":"app","branch":"main","ephemeral":false,` +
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
	// Cases that need a real repo (ref resolution).
	gitAvailable(t)

	newAPI := func(t *testing.T, repos []config.Repo) *apiTest {
		t.Helper()
		at := newTestAPI(t, nil)
		at.cfg.Repos = repos
		at.a.upFn = func(ctx context.Context, repo, ref, name string) (store.Deployment, error) {
			return store.Deployment{Name: name}, nil
		}
		return at
	}

	repoURL := newSourceRepo(t, t.TempDir())
	staticRepo := config.Repo{Name: "site", URL: repoURL, Build: config.Build{Output: "dist"}}
	derivableErrRepo := config.Repo{Name: "blank", URL: repoURL}
	process := processRepo(repoURL)

	tests := []struct {
		name       string
		repos      []config.Repo
		body       string
		wantStatus int
		wantCode   string
	}{
		{"malformed JSON", []config.Repo{process}, `{"repo":`, http.StatusBadRequest, "bad_request"},
		{"missing repo", []config.Repo{process}, `{"branch":"main"}`, http.StatusBadRequest, "bad_request"},
		{"unknown repo", []config.Repo{process}, `{"repo":"nope","branch":"main"}`, http.StatusNotFound, "not_found"},
		{"unknown branch", []config.Repo{process}, `{"repo":"app","branch":"does-not-exist"}`, http.StatusUnprocessableEntity, "invalid"},
		{"static repo", []config.Repo{staticRepo}, `{"repo":"site","branch":"main"}`, http.StatusUnprocessableEntity, "invalid"},
		{"underivable repo", []config.Repo{derivableErrRepo}, `{"repo":"blank","branch":"main"}`, http.StatusUnprocessableEntity, "invalid"},
		{"reserved name", []config.Repo{process}, `{"repo":"app","branch":"main","name":"ui"}`, http.StatusUnprocessableEntity, "invalid"},
		{"unclean name", []config.Repo{process}, `{"repo":"app","branch":"main","name":"Bad Name"}`, http.StatusUnprocessableEntity, "invalid"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			at := newAPI(t, tc.repos)
			rr := doRequest(t, at.a.Handler(), "POST", "/deployments", tc.body, nil)
			if rr.Code != tc.wantStatus {
				t.Fatalf("status = %d, want %d; body %s", rr.Code, tc.wantStatus, rr.Body.String())
			}
			assertErrorCode(t, rr, tc.wantCode)
		})
	}

	t.Run("name in use", func(t *testing.T) {
		at := newAPI(t, []config.Repo{process})
		seedRecord(t, at.st, liveProcessRecord("app"))
		rr := doRequest(t, at.a.Handler(), "POST", "/deployments", `{"repo":"app"}`, nil)
		if rr.Code != http.StatusConflict {
			t.Fatalf("status = %d, want 409", rr.Code)
		}
		assertErrorCode(t, rr, "conflict")
	})
}

func TestCreateDeploymentNoPorts(t *testing.T) {
	gitAvailable(t)
	at := newTestAPI(t, nil)
	at.cfg.Repos = []config.Repo{processRepo(newSourceRepo(t, t.TempDir()))}
	at.a.upFn = func(ctx context.Context, repo, ref, name string) (store.Deployment, error) {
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

	rr := doRequest(t, at.a.Handler(), "POST", "/deployments", `{"repo":"app","branch":"main"}`, nil)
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

func TestRedeployNonProcessAndMissing(t *testing.T) {
	t.Run("non-process", func(t *testing.T) {
		at := newTestAPI(t, nil)
		rec := liveProcessRecord("app-main")
		rec.Kind = "static"
		seedRecord(t, at.st, rec)
		rr := doRequest(t, at.a.Handler(), "POST", "/deployments/app-main/redeploy", "", nil)
		if rr.Code != http.StatusUnprocessableEntity {
			t.Fatalf("status = %d, want 422", rr.Code)
		}
		assertErrorCode(t, rr, "invalid")
	})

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

	t.Run("non-process is invalid", func(t *testing.T) {
		at := newTestAPI(t, nil)
		rec := liveProcessRecord("app-main")
		rec.Kind = "static"
		seedRecord(t, at.st, rec)
		rr := doRequest(t, at.a.Handler(), "POST", "/deployments/app-main/restart", "", nil)
		if rr.Code != http.StatusUnprocessableEntity {
			t.Fatalf("status = %d, want 422", rr.Code)
		}
		assertErrorCode(t, rr, "invalid")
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
