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
	addProject(t, at, processProject(newSourceRepo(t, t.TempDir())))
	at.a.upFn = func(ctx context.Context, project, ref, name string) (store.Deployment, error) {
		return store.Deployment{Name: name, State: store.StateLive}, nil
	}

	rr := doRequest(t, at.a.Handler(), "POST", "/deployments", `{"project":"app","branch":"main","temporary":true,"ttl_days":3}`, nil)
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
	addProject(t, at, processProject(newSourceRepo(t, t.TempDir())))
	at.a.upFn = func(ctx context.Context, project, ref, name string) (store.Deployment, error) {
		return store.Deployment{Name: name}, nil
	}

	rr := doRequest(t, at.a.Handler(), "POST", "/deployments", `{"project":"app","branch":"main","temporary":true}`, nil)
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
	addProject(t, at2, processProject(newSourceRepo(t, t.TempDir())))
	at2.a.upFn = func(ctx context.Context, project, ref, name string) (store.Deployment, error) {
		return store.Deployment{Name: name}, nil
	}
	rr = doRequest(t, at2.a.Handler(), "POST", "/deployments", `{"project":"app","branch":"main"}`, nil)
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
	addProject(t, at, processProject(newSourceRepo(t, t.TempDir())))

	rr := doRequest(t, at.a.Handler(), "POST", "/deployments", `{"project":"app","branch":"main","temporary":true,"ttl_days":-1}`, nil)
	if rr.Code != http.StatusUnprocessableEntity {
		t.Fatalf("status = %d, want 422; body %s", rr.Code, rr.Body.String())
	}
	assertErrorCode(t, rr, "invalid")
}
