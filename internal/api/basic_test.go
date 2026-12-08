package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/drewlyton/taildeploy/internal/config"
	"github.com/drewlyton/taildeploy/internal/git"
	"github.com/drewlyton/taildeploy/internal/ports"
	"github.com/drewlyton/taildeploy/internal/reconcile"
	"github.com/drewlyton/taildeploy/internal/store"
)

func TestPresentWireShape(t *testing.T) {
	d := store.Deployment{
		Name:      "n",
		Repo:      "r",
		Ref:       "ref",
		Commit:    "c",
		Kind:      "process",
		State:     store.StateLive,
		URL:       "https://u.example",
		Ports:     nil,
		Tag:       "t",
		Tracked:   true,
		Error:     "",
		CreatedAt: fixedTime,
		UpdatedAt: fixedTime,
		// BuiltAt is the zero time.
	}

	got := present(d)
	data, err := json.Marshal(got)
	if err != nil {
		t.Fatal(err)
	}

	var m map[string]any
	if err := json.Unmarshal(data, &m); err != nil {
		t.Fatal(err)
	}
	want := []string{"name", "repo", "ref", "commit", "kind", "build", "run", "ephemeral", "state", "url", "ports", "tag", "tracked", "error", "created_at", "updated_at", "built_at"}
	if len(m) != len(want) {
		t.Fatalf("field count = %d, want %d; fields = %v", len(m), len(want), reflect.ValueOf(m).MapKeys())
	}
	for _, k := range want {
		if _, ok := m[k]; !ok {
			t.Errorf("missing field %q (have %v)", k, reflect.ValueOf(m).MapKeys())
		}
	}

	// A nil Ports slice must serialize as [], never null.
	if m["ports"] == nil {
		t.Error("ports is null; want an empty array")
	}
	// built_at must be "" for the zero time, never "0001-01-01T00:00:00Z".
	if m["built_at"] != "" {
		t.Errorf("built_at = %q, want empty string", m["built_at"])
	}
	if m["created_at"] != fixedTime.Format("2006-01-02T15:04:05Z07:00") {
		t.Errorf("created_at = %q, want %q", m["created_at"], fixedTime.Format("2006-01-02T15:04:05Z07:00"))
	}
}

func TestPresentBuiltAtRFC3339(t *testing.T) {
	d := store.Deployment{Name: "n", BuiltAt: fixedTime, CreatedAt: fixedTime, UpdatedAt: fixedTime}
	got := present(d)
	if got.BuiltAt != fixedTime.Format("2006-01-02T15:04:05Z07:00") {
		t.Errorf("BuiltAt = %q, want RFC3339", got.BuiltAt)
	}
}

func TestClassifyMapsSentinels(t *testing.T) {
	cases := []struct {
		name   string
		err    error
		status int
		code   string
	}{
		{"typed conflict", errConflictf("x"), http.StatusConflict, "conflict"},
		{"bare conflict", errConflict, http.StatusConflict, "conflict"},
		{"store not found", store.ErrNotFound, http.StatusNotFound, "not_found"},
		{"wrapped store not found", fmt.Errorf("down: %w", store.ErrNotFound), http.StatusNotFound, "not_found"},
		{"no ports", ports.ErrNoPorts, http.StatusServiceUnavailable, "no_ports"},
		{"git no ref", git.ErrNoRef, http.StatusUnprocessableEntity, "invalid"},
		{"not implemented", reconcile.ErrNotImplemented, http.StatusUnprocessableEntity, "invalid"},
		{"typed bad request", errBadRequestf("y"), http.StatusBadRequest, "bad_request"},
		{"everything else", errors.New("boom"), http.StatusInternalServerError, "internal"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			status, code := classify(tc.err)
			if status != tc.status || code != tc.code {
				t.Errorf("classify(%v) = (%d, %q), want (%d, %q)", tc.err, status, code, tc.status, tc.code)
			}
		})
	}
}

func TestHealth(t *testing.T) {
	at := newTestAPI(t, nil)
	rr := doRequest(t, at.a.Handler(), "GET", "/health", "", nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rr.Code)
	}
	if ct := rr.Header().Get("Content-Type"); ct != "application/json" {
		t.Errorf("Content-Type = %q, want application/json", ct)
	}
	if strings.TrimSpace(rr.Body.String()) != `{"status":"ok"}` {
		t.Errorf("body = %q, want {\"status\":\"ok\"}", rr.Body.String())
	}
}

func TestMeIdentityGating(t *testing.T) {
	// Identity off: forged headers must be ignored and no caller recorded.
	at := newTestAPI(t, nil)
	headers := map[string]string{
		"Tailscale-User-Login": "attacker@example.invalid",
		"Tailscale-User-Name":  "Attacker",
	}

	rr := doRequest(t, at.a.Handler(), "GET", "/me", "", headers)
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rr.Code)
	}
	var me struct {
		Login         string `json:"login"`
		Name          string `json:"name"`
		Authenticated bool   `json:"authenticated"`
	}
	decodeJSON(t, rr, &me)
	if me.Login != "" || me.Name != "" || me.Authenticated {
		t.Fatalf("me = %+v, want all empty and authenticated=false when identity is off", me)
	}

	// A mutating action with the same forged headers records nothing.
	seedRecord(t, at.st, liveProcessRecord("app-main"))
	rr = doRequest(t, at.a.Handler(), "DELETE", "/deployments/app-main", "", headers)
	if rr.Code != http.StatusNoContent {
		t.Fatalf("DELETE status = %d, want 204", rr.Code)
	}
	if got := at.logBuf.String(); got != "" {
		t.Fatalf("caller recorded with identity off: %q", got)
	}
}

func TestMeIdentityOn(t *testing.T) {
	at := newTestAPI(t, func(o *Options) { o.Config.Identity = true })

	// No login header: not authenticated.
	rr := doRequest(t, at.a.Handler(), "GET", "/me", "", nil)
	var me struct {
		Login         string `json:"login"`
		Name          string `json:"name"`
		Authenticated bool   `json:"authenticated"`
	}
	decodeJSON(t, rr, &me)
	if me.Login != "" || me.Name != "" || me.Authenticated {
		t.Fatalf("me (no header) = %+v, want empty and authenticated=false", me)
	}

	// With a login header: the values pass through and the caller is recorded
	// on a mutating action.
	headers := map[string]string{
		"Tailscale-User-Login": "alice@example.invalid",
		"Tailscale-User-Name":  "Alice",
	}
	rr = doRequest(t, at.a.Handler(), "GET", "/me", "", headers)
	decodeJSON(t, rr, &me)
	if me.Login != "alice@example.invalid" || me.Name != "Alice" || !me.Authenticated {
		t.Fatalf("me = %+v, want alice's identity authenticated", me)
	}

	seedRecord(t, at.st, liveProcessRecord("app-main"))
	rr = doRequest(t, at.a.Handler(), "DELETE", "/deployments/app-main", "", headers)
	if rr.Code != http.StatusNoContent {
		t.Fatalf("DELETE status = %d, want 204", rr.Code)
	}
	if want := `delete "app-main" by alice@example.invalid`; !strings.Contains(at.logBuf.String(), want) {
		t.Fatalf("log = %q, want it to contain %q", at.logBuf.String(), want)
	}
}

// TestURLIsOnlyEchoed is the mutation check for invariant 6: present() echoes
// record.URL verbatim. A URL that cannot be derived from name/commit/repo is
// stored, and the API must hand it back unchanged; any URL-construction code
// added to the package would produce a different value and fail this test.
func TestURLIsOnlyEchoed(t *testing.T) {
	at := newTestAPI(t, nil)
	rec := liveProcessRecord("app-main")
	rec.URL = "https://opaque.invalid/some/path?x=1&y=2" // underivable from anything else
	seedRecord(t, at.st, rec)

	rr := doRequest(t, at.a.Handler(), "GET", "/deployments/app-main", "", nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rr.Code)
	}
	var got struct {
		URL string `json:"url"`
	}
	decodeJSON(t, rr, &got)
	if got.URL != rec.URL {
		t.Fatalf("url = %q, want the stored URL %q verbatim", got.URL, rec.URL)
	}
}

func TestReposListAndRefs(t *testing.T) {
	gitAvailable(t)
	at := newTestAPI(t, nil)

	// No repos configured: an empty array, never null.
	rr := doRequest(t, at.a.Handler(), "GET", "/repos", "", nil)
	var repos struct {
		Repos []string `json:"repos"`
	}
	decodeJSON(t, rr, &repos)
	if repos.Repos == nil || len(repos.Repos) != 0 {
		t.Fatalf("repos = %#v, want a non-nil empty array", repos.Repos)
	}

	// Two repos, in config order.
	repoURL := newSourceRepo(t, t.TempDir())
	runGit(t, repoURL, "branch", "feature/x")
	runGit(t, repoURL, "branch", "another")
	at.cfg.Repos = []config.Repo{
		processRepo(repoURL), // "app"
		{Name: "site", URL: repoURL, Run: config.Run{Command: []string{"true"}, Ports: 1}},
	}

	rr = doRequest(t, at.a.Handler(), "GET", "/repos", "", nil)
	decodeJSON(t, rr, &repos)
	if !reflect.DeepEqual(repos.Repos, []string{"app", "site"}) {
		t.Fatalf("repos = %v, want [app site]", repos.Repos)
	}

	// Refs for a known repo, from real git ls-remote.
	rr = doRequest(t, at.a.Handler(), "GET", "/repos/app/refs", "", nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body %s", rr.Code, rr.Body.String())
	}
	var refs struct {
		Refs []string `json:"refs"`
	}
	decodeJSON(t, rr, &refs)
	if refs.Refs == nil {
		t.Fatal("refs is null; want an array")
	}
	for _, want := range []string{"main", "feature/x", "another"} {
		found := false
		for _, got := range refs.Refs {
			if got == want {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("refs = %v, missing %q", refs.Refs, want)
		}
	}

	// Unknown repo is 404 not_found.
	rr = doRequest(t, at.a.Handler(), "GET", "/repos/nope/refs", "", nil)
	if rr.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", rr.Code)
	}
	assertErrorCode(t, rr, "not_found")
}

func TestListAndGetDeployments(t *testing.T) {
	at := newTestAPI(t, nil)

	// Empty list is a JSON array, never null.
	rr := doRequest(t, at.a.Handler(), "GET", "/deployments", "", nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rr.Code)
	}
	if !strings.HasPrefix(strings.TrimSpace(rr.Body.String()), "[") {
		t.Fatalf("body = %q, want a JSON array", rr.Body.String())
	}

	seedRecord(t, at.st, liveProcessRecord("app-main"))

	rr = doRequest(t, at.a.Handler(), "GET", "/deployments", "", nil)
	var list []deploymentJSON
	decodeJSON(t, rr, &list)
	if len(list) != 1 || list[0].Name != "app-main" || list[0].State != "live" {
		t.Fatalf("list = %+v, want one live app-main", list)
	}

	// Single record, URL echoed verbatim.
	rr = doRequest(t, at.a.Handler(), "GET", "/deployments/app-main", "", nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rr.Code)
	}
	var one struct {
		URL string `json:"url"`
	}
	decodeJSON(t, rr, &one)
	if one.URL != "https://app-main.example.ts.net" {
		t.Errorf("URL = %q, want the stored URL verbatim", one.URL)
	}

	// Missing is 404 not_found.
	rr = doRequest(t, at.a.Handler(), "GET", "/deployments/nope", "", nil)
	if rr.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", rr.Code)
	}
	assertErrorCode(t, rr, "not_found")
}

func assertErrorCode(t *testing.T, rr *httptest.ResponseRecorder, code string) {
	t.Helper()
	var body struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode error body: %v", err)
	}
	if body.Error.Code != code {
		t.Fatalf("error.code = %q, want %q", body.Error.Code, code)
	}
}
