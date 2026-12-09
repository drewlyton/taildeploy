package api

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/drewlyton/taildeploy/internal/store"
)

// TestProjectWriteLifecycleFields pins that a project write carries the
// lifecycle defaults, that a replacement clears an omitted one, and that a
// negative lifetime is a 422.
func TestProjectWriteLifecycleFields(t *testing.T) {
	at := newTestAPI(t, nil)
	h := at.a.Handler()

	rr := doRequest(t, h, "POST", "/projects", `{"name":"app","url":"u","run":{"command":["true"]},"ephemeral":false,"temporary":true,"ttl_days":30}`, nil)
	if rr.Code != http.StatusCreated {
		t.Fatalf("POST project = %d, want 201; body %s", rr.Code, rr.Body.String())
	}
	var got projectJSON
	decodeJSON(t, rr, &got)
	if got.Ephemeral == nil || *got.Ephemeral != false ||
		got.Temporary == nil || *got.Temporary != true || got.TTLDays != 30 {
		t.Fatalf("POST project body = %+v, want ephemeral=false temporary=true ttl_days=30", got)
	}
	var present map[string]json.RawMessage
	decodeJSON(t, rr, &present)
	for _, k := range []string{"ephemeral", "temporary", "ttl_days"} {
		if _, ok := present[k]; !ok {
			t.Errorf("response is missing %q: %s", k, rr.Body.String())
		}
	}

	// PUT is a replacement: an omitted default clears back to the constant.
	rr = doRequest(t, h, "PUT", "/projects/app", `{"url":"u","run":{"command":["true"]}}`, nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("PUT project = %d, want 200; body %s", rr.Code, rr.Body.String())
	}
	var cleared map[string]json.RawMessage
	decodeJSON(t, rr, &cleared)
	for _, k := range []string{"ephemeral", "temporary", "ttl_days"} {
		if _, ok := cleared[k]; ok {
			t.Errorf("cleared %q is still present: %s", k, rr.Body.String())
		}
	}
	if stored, _ := at.rs.Get("app"); stored.Ephemeral != nil || stored.Temporary != nil || stored.TTLDays != 0 {
		t.Errorf("stored after PUT = %+v, want the defaults cleared", stored)
	}

	rr = doRequest(t, h, "POST", "/projects", `{"name":"bad","url":"u","run":{"command":["true"]},"ttl_days":-1}`, nil)
	if rr.Code != http.StatusUnprocessableEntity {
		t.Fatalf("POST negative ttl = %d, want 422; body %s", rr.Code, rr.Body.String())
	}
	assertErrorCode(t, rr, "invalid")
}

// TestCreateInheritsProjectLifecycle proves the project layer is live: a
// deployment created from a project that declares a lifetime inherits it with
// no request fields, and the request can still turn it off.
func TestCreateInheritsProjectLifecycle(t *testing.T) {
	gitAvailable(t)
	at := newTestAPI(t, nil)

	ephemeral, temporary := false, true
	project := processProject(newSourceRepo(t, t.TempDir()))
	project.Ephemeral = &ephemeral
	project.Temporary = &temporary
	project.TTLDays = 30
	addProject(t, at, project)
	at.a.upFn = func(context.Context, string, string, string) (store.Deployment, error) {
		return store.Deployment{State: store.StateLive}, nil
	}

	rr := doRequest(t, at.a.Handler(), "POST", "/deployments", `{"project":"app"}`, nil)
	if rr.Code != http.StatusCreated {
		t.Fatalf("status = %d, want 201; body %s", rr.Code, rr.Body.String())
	}
	var got deploymentJSON
	decodeJSON(t, rr, &got)
	if got.Ephemeral {
		t.Errorf("ephemeral = true, want false (the project's default)")
	}
	if !got.Temporary || got.TTLDays != 30 {
		t.Errorf("temporary/ttl_days = %v/%d, want true/30", got.Temporary, got.TTLDays)
	}
	if want := fixedTime.AddDate(0, 0, 30).Format(time.RFC3339); got.ExpiresAt != want {
		t.Errorf("expires_at = %q, want %q", got.ExpiresAt, want)
	}

	// The request wins over the project.
	rr = doRequest(t, at.a.Handler(), "POST", "/deployments", `{"project":"app","name":"persistent","temporary":false}`, nil)
	if rr.Code != http.StatusCreated {
		t.Fatalf("status = %d, want 201; body %s", rr.Code, rr.Body.String())
	}
	var plain deploymentJSON
	decodeJSON(t, rr, &plain)
	if plain.Temporary || plain.ExpiresAt != "" {
		t.Errorf("override = Temporary %v ExpiresAt %q, want false/\"\"", plain.Temporary, plain.ExpiresAt)
	}
}
