package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"testing"

	"github.com/drewlyton/tailsite/internal/repos"
	"github.com/drewlyton/tailsite/internal/spec"
)

// TestRepoWrites drives the whole repo-management surface at the handler seam:
// create, read one, replace, and delete, with the persisted entry asserted after
// each write. It is the contract a management UI is built on.
func TestRepoWrites(t *testing.T) {
	at := newTestAPI(t, nil)
	h := at.a.Handler()

	// One entry read before anything exists.
	rr := doRequest(t, h, "GET", "/repos/app", "", nil)
	if rr.Code != http.StatusNotFound {
		t.Fatalf("GET unknown repo = %d, want 404; body %s", rr.Code, rr.Body.String())
	}
	assertErrorCode(t, rr, "not_found")

	// Create.
	create := `{"name":"app","url":"https://example.invalid/app.git",` +
		`"build":{"command":["npm","ci"]},` +
		`"run":{"command":["npm","start"],"ports":1,"health":"/","env":{"APP_ENV":"staging"}}}`
	rr = doRequest(t, h, "POST", "/repos", create, nil)
	if rr.Code != http.StatusCreated {
		t.Fatalf("POST repo = %d, want 201; body %s", rr.Code, rr.Body.String())
	}
	var got repoJSON
	decodeJSON(t, rr, &got)
	if got.Name != "app" || got.URL != "https://example.invalid/app.git" {
		t.Errorf("POST repo body = %+v, want the created entry", got)
	}
	if got.Build == nil || got.Run == nil || got.Run.Env["APP_ENV"] != "staging" {
		t.Errorf("POST repo overrides = %+v, want build and run round-tripped", got)
	}

	stored, ok := at.rs.Get("app")
	if !ok || stored.URL != got.URL || stored.Run == nil || stored.Run.Ports != 1 {
		t.Fatalf("persisted repo = %+v %v, want the created entry", stored, ok)
	}

	// The create form's list sees it.
	rr = doRequest(t, h, "GET", "/repos", "", nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("GET /repos = %d, want 200", rr.Code)
	}
	var list struct {
		Repos []string `json:"repos"`
	}
	decodeJSON(t, rr, &list)
	if len(list.Repos) != 1 || list.Repos[0] != "app" {
		t.Fatalf("GET /repos = %v, want [app]", list.Repos)
	}

	// Read one.
	rr = doRequest(t, h, "GET", "/repos/app", "", nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("GET repo = %d, want 200; body %s", rr.Code, rr.Body.String())
	}
	var one repoJSON
	decodeJSON(t, rr, &one)
	if one.Run == nil || one.Run.Command[1] != "start" {
		t.Errorf("GET repo = %+v, want the run override", one)
	}

	// A duplicate name is a conflict, not a second entry.
	rr = doRequest(t, h, "POST", "/repos", `{"name":"app","url":"https://example.invalid/other.git"}`, nil)
	if rr.Code != http.StatusConflict {
		t.Fatalf("POST duplicate = %d, want 409; body %s", rr.Code, rr.Body.String())
	}
	assertErrorCode(t, rr, "conflict")

	// Replace: a changed URL and no overrides. Omitted build/run must be gone
	// from the wire, and cleared from the file.
	rr = doRequest(t, h, "PUT", "/repos/app", `{"url":"https://example.invalid/app-v2.git"}`, nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("PUT repo = %d, want 200; body %s", rr.Code, rr.Body.String())
	}
	var raw map[string]json.RawMessage
	decodeJSON(t, rr, &raw)
	if _, present := raw["run"]; present {
		t.Errorf("PUT body has a run key it cleared: %s", rr.Body.String())
	}
	if _, present := raw["build"]; present {
		t.Errorf("PUT body has a build key it cleared: %s", rr.Body.String())
	}
	stored, _ = at.rs.Get("app")
	if stored.URL != "https://example.invalid/app-v2.git" || stored.Run != nil || stored.Build != nil {
		t.Fatalf("persisted repo after PUT = %+v, want the replacement with no overrides", stored)
	}

	// A name in the body that is not the path is refused: an edit cannot rename.
	rr = doRequest(t, h, "PUT", "/repos/app", `{"name":"other","url":"u"}`, nil)
	if rr.Code != http.StatusUnprocessableEntity {
		t.Fatalf("PUT rename = %d, want 422; body %s", rr.Code, rr.Body.String())
	}
	assertErrorCode(t, rr, "invalid")

	// Replace an entry that does not exist.
	rr = doRequest(t, h, "PUT", "/repos/ghost", `{"url":"u"}`, nil)
	if rr.Code != http.StatusNotFound {
		t.Fatalf("PUT unknown repo = %d, want 404; body %s", rr.Code, rr.Body.String())
	}

	// Delete, then it is gone, and a second delete is a 404.
	rr = doRequest(t, h, "DELETE", "/repos/app", "", nil)
	if rr.Code != http.StatusNoContent {
		t.Fatalf("DELETE repo = %d, want 204; body %s", rr.Code, rr.Body.String())
	}
	rr = doRequest(t, h, "GET", "/repos/app", "", nil)
	if rr.Code != http.StatusNotFound {
		t.Fatalf("GET deleted repo = %d, want 404", rr.Code)
	}
	rr = doRequest(t, h, "DELETE", "/repos/app", "", nil)
	if rr.Code != http.StatusNotFound {
		t.Fatalf("DELETE deleted repo = %d, want 404", rr.Code)
	}
}

// TestRepoWriteValidation is the rejection table for the repo writes: a
// malformed body is a 400, and an entry that cannot be stored or could never run
// is a 422 — including the create path's run rules, applied here so a bad repo
// is refused when it is written rather than making every create for it fail.
func TestRepoWriteValidation(t *testing.T) {
	cases := []struct {
		name       string
		method     string
		target     string
		body       string
		wantStatus int
		wantCode   string
	}{
		{"malformed json", "POST", "/repos", `{`, http.StatusBadRequest, "bad_request"},
		{"missing name", "POST", "/repos", `{"url":"u"}`, http.StatusUnprocessableEntity, "invalid"},
		{"missing url", "POST", "/repos", `{"name":"a"}`, http.StatusUnprocessableEntity, "invalid"},
		{"slash in name", "POST", "/repos", `{"name":"a/b","url":"u"}`, http.StatusUnprocessableEntity, "invalid"},
		{
			name: "relative run command", method: "POST", target: "/repos",
			body:       `{"name":"a","url":"u","run":{"command":["../bin/app"]}}`,
			wantStatus: http.StatusUnprocessableEntity, wantCode: "invalid",
		},
		{
			name: "illegal env key", method: "POST", target: "/repos",
			body:       `{"name":"a","url":"u","run":{"command":["go"],"env":{"1BAD":"x"}}}`,
			wantStatus: http.StatusUnprocessableEntity, wantCode: "invalid",
		},
		{
			name: "empty run override is valid", method: "POST", target: "/repos",
			body: `{"name":"ok","url":"u","run":{}}`, wantStatus: http.StatusCreated,
		},
		{
			name: "placeholders are resolved, not path-checked", method: "POST", target: "/repos",
			body:       `{"name":"ok","url":"u","run":{"command":["${RELEASE}/app"]}}`,
			wantStatus: http.StatusCreated,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			at := newTestAPI(t, nil)
			rr := doRequest(t, at.a.Handler(), tc.method, tc.target, tc.body, nil)
			if rr.Code != tc.wantStatus {
				t.Fatalf("status = %d, want %d; body %s", rr.Code, tc.wantStatus, rr.Body.String())
			}
			if tc.wantCode != "" {
				assertErrorCode(t, rr, tc.wantCode)
			}
			// A rejected write leaves nothing behind.
			if tc.wantStatus != http.StatusCreated {
				if _, ok := at.rs.Get("a"); ok {
					t.Error("a rejected write persisted an entry")
				}
			}
		})
	}
}

// TestRepoAddedViaAPIHasRefs proves a repo written through the API is the one
// the daemon reads: the refs endpoint, which resolves the same store, answers
// for it without a restart.
func TestRepoAddedViaAPIHasRefs(t *testing.T) {
	gitAvailable(t)
	src := newSourceRepo(t, t.TempDir())
	at := newTestAPI(t, nil)
	h := at.a.Handler()

	rr := doRequest(t, h, "POST", "/repos", fmt.Sprintf(`{"name":"app","url":%q}`, src), nil)
	if rr.Code != http.StatusCreated {
		t.Fatalf("POST repo = %d, want 201; body %s", rr.Code, rr.Body.String())
	}

	rr = doRequest(t, h, "GET", "/repos/app/refs", "", nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("GET refs = %d, want 200; body %s", rr.Code, rr.Body.String())
	}
	var got struct {
		Refs    []string `json:"refs"`
		Default string   `json:"default"`
	}
	decodeJSON(t, rr, &got)
	if got.Default != "main" || len(got.Refs) != 1 || got.Refs[0] != "main" {
		t.Fatalf("refs = %+v, want main and default main", got)
	}
}

// TestPresentRepoOmitsUnsetOverrides pins the wire shape: name and url always,
// build and run only when the repo declares them, and run.ports present inside
// a run block (0 means inherit).
func TestPresentRepoOmitsUnsetOverrides(t *testing.T) {
	plain := presentRepo(repos.Repo{Name: "app", URL: "u"})
	data, err := json.Marshal(plain)
	if err != nil {
		t.Fatal(err)
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"name", "url"} {
		if _, ok := raw[k]; !ok {
			t.Errorf("missing %q in %s", k, data)
		}
	}
	for _, k := range []string{"build", "run"} {
		if _, ok := raw[k]; ok {
			t.Errorf("unexpected %q in %s", k, data)
		}
	}

	withRun := presentRepo(repos.Repo{Name: "app", URL: "u", Run: &spec.Run{Command: []string{"go"}}})
	data, err = json.Marshal(withRun)
	if err != nil {
		t.Fatal(err)
	}
	var rawRun map[string]json.RawMessage
	if err := json.Unmarshal(data, &rawRun); err != nil {
		t.Fatal(err)
	}
	var run map[string]json.RawMessage
	if err := json.Unmarshal(rawRun["run"], &run); err != nil {
		t.Fatalf("decode run: %v", err)
	}
	if _, ok := run["ports"]; !ok {
		t.Errorf("run block has no ports key: %s", data)
	}
}
