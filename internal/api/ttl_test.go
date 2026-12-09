package api

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/drewlyton/taildeploy/internal/store"
)

// TestCreateDeploymentTemporary pins the create-side TTL contract: a
// temporary request records its lifetime and an absolute expiry, and a
// persistent one carries neither.
func TestCreateDeploymentTemporary(t *testing.T) {
	gitAvailable(t)
	at := newTestAPI(t, nil)
	addRepo(t, at, processRepo(newSourceRepo(t, t.TempDir())))
	at.a.upFn = func(ctx context.Context, repo, ref, name string) (store.Deployment, error) {
		return store.Deployment{Name: name, State: store.StateLive}, nil
	}

	rr := doRequest(t, at.a.Handler(), "POST", "/deployments", `{"repo":"app","branch":"main","temporary":true,"ttl_days":3}`, nil)
	if rr.Code != http.StatusCreated {
		t.Fatalf("status = %d, want 201; body %s", rr.Code, rr.Body.String())
	}
	var got deploymentJSON
	decodeJSON(t, rr, &got)
	if !got.Temporary || got.TTLDays != 3 {
		t.Errorf("temporary/ttl_days = %v/%d, want true/3", got.Temporary, got.TTLDays)
	}
	want := fixedTime.AddDate(0, 0, 3).Format(time.RFC3339)
	if got.ExpiresAt != want {
		t.Errorf("expires_at = %q, want %q", got.ExpiresAt, want)
	}

	rec, err := at.st.Get("app")
	if err != nil {
		t.Fatal(err)
	}
	if !rec.Temporary || rec.TTLDays != 3 || !rec.ExpiresAt.Equal(fixedTime.AddDate(0, 0, 3)) {
		t.Errorf("stored record = Temporary=%v TTLDays=%d ExpiresAt=%v", rec.Temporary, rec.TTLDays, rec.ExpiresAt)
	}
}

// TestCreateDeploymentTemporaryDefaultsSevenDays pins the default the UI sends
// nothing for: temporary with no days is seven, and a persistent deployment
// reports no expiry.
func TestCreateDeploymentTemporaryDefaultsSevenDays(t *testing.T) {
	gitAvailable(t)
	at := newTestAPI(t, nil)
	addRepo(t, at, processRepo(newSourceRepo(t, t.TempDir())))
	at.a.upFn = func(ctx context.Context, repo, ref, name string) (store.Deployment, error) {
		return store.Deployment{Name: name}, nil
	}

	rr := doRequest(t, at.a.Handler(), "POST", "/deployments", `{"repo":"app","branch":"main","temporary":true}`, nil)
	if rr.Code != http.StatusCreated {
		t.Fatalf("status = %d, want 201; body %s", rr.Code, rr.Body.String())
	}
	var got deploymentJSON
	decodeJSON(t, rr, &got)
	if !got.Temporary || got.TTLDays != store.DefaultTTLDays {
		t.Errorf("temporary/ttl_days = %v/%d, want true/%d", got.Temporary, got.TTLDays, store.DefaultTTLDays)
	}
	want := fixedTime.AddDate(0, 0, store.DefaultTTLDays).Format(time.RFC3339)
	if got.ExpiresAt != want {
		t.Errorf("expires_at = %q, want %q", got.ExpiresAt, want)
	}

	// A plain create is persistent and reports no expiry.
	at2 := newTestAPI(t, nil)
	addRepo(t, at2, processRepo(newSourceRepo(t, t.TempDir())))
	at2.a.upFn = func(ctx context.Context, repo, ref, name string) (store.Deployment, error) {
		return store.Deployment{Name: name}, nil
	}
	rr = doRequest(t, at2.a.Handler(), "POST", "/deployments", `{"repo":"app","branch":"main"}`, nil)
	if rr.Code != http.StatusCreated {
		t.Fatalf("status = %d, want 201; body %s", rr.Code, rr.Body.String())
	}
	var plain deploymentJSON
	decodeJSON(t, rr, &plain)
	if plain.Temporary || plain.TTLDays != 0 || plain.ExpiresAt != "" {
		t.Errorf("persistent deployment reported Temporary=%v TTLDays=%d ExpiresAt=%q, want false/0/\"\"",
			plain.Temporary, plain.TTLDays, plain.ExpiresAt)
	}
}

// TestCreateDeploymentRejectsNegativeTTL pins that a bad temporary lifetime is
// a 422 at creation, before any build.
func TestCreateDeploymentRejectsNegativeTTL(t *testing.T) {
	gitAvailable(t)
	at := newTestAPI(t, nil)
	addRepo(t, at, processRepo(newSourceRepo(t, t.TempDir())))

	rr := doRequest(t, at.a.Handler(), "POST", "/deployments", `{"repo":"app","branch":"main","temporary":true,"ttl_days":-1}`, nil)
	if rr.Code != http.StatusUnprocessableEntity {
		t.Fatalf("status = %d, want 422; body %s", rr.Code, rr.Body.String())
	}
	assertErrorCode(t, rr, "invalid")
}

// TestResumeIsAsync pins the resume contract, mirroring redeploy: a stopped
// deployment is atomically moved to building and the re-up is dispatched
// without blocking the response.
func TestResumeIsAsync(t *testing.T) {
	at := newTestAPI(t, nil)
	rec := liveProcessRecord("app-main")
	rec.State = store.StateStopped
	rec.Temporary = true
	rec.TTLDays = 7
	rec.ExpiresAt = fixedTime.Add(-time.Hour)
	seedRecord(t, at.st, rec)

	entered := make(chan struct{}, 1)
	release := make(chan struct{})
	done := make(chan struct{})
	at.a.resumeFn = func(ctx context.Context, name string, reservedAt time.Time) (store.Deployment, error) {
		entered <- struct{}{}
		<-release
		close(done)
		return store.Deployment{Name: name, State: store.StateLive}, nil
	}

	rr := doRequest(t, at.a.Handler(), "POST", "/deployments/app-main/resume", "", nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body %s", rr.Code, rr.Body.String())
	}
	var got deploymentJSON
	decodeJSON(t, rr, &got)
	if got.State != "building" {
		t.Fatalf("state = %q, want building", got.State)
	}
	// The record keeps its URL and expiry through the reservation.
	if got.URL != rec.URL || !got.Temporary {
		t.Errorf("resume response = %+v, want URL and temporary preserved", got)
	}

	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		t.Fatal("resume job did not start after the response returned")
	}
	close(release)
	<-done
}

// TestResumeRejectsNonStopped pins that resume is only for a stopped
// deployment: every other state is a 409 and the record is untouched.
func TestResumeRejectsNonStopped(t *testing.T) {
	for _, state := range []store.State{store.StateLive, store.StateBuilding, store.StateStarting, store.StateFailed} {
		t.Run(string(state), func(t *testing.T) {
			at := newTestAPI(t, nil)
			rec := liveProcessRecord("app-main")
			rec.State = state
			seedRecord(t, at.st, rec)

			rr := doRequest(t, at.a.Handler(), "POST", "/deployments/app-main/resume", "", nil)
			if rr.Code != http.StatusConflict {
				t.Fatalf("status = %d, want 409; body %s", rr.Code, rr.Body.String())
			}
			assertErrorCode(t, rr, "conflict")

			got, err := at.st.Get("app-main")
			if err != nil {
				t.Fatal(err)
			}
			if got.State != state {
				t.Errorf("state = %q, want unchanged %q", got.State, state)
			}
		})
	}
}

// TestResumeMissing pins the 404 for an unknown deployment.
func TestResumeMissing(t *testing.T) {
	at := newTestAPI(t, nil)
	rr := doRequest(t, at.a.Handler(), "POST", "/deployments/nope/resume", "", nil)
	if rr.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", rr.Code)
	}
	assertErrorCode(t, rr, "not_found")
}
