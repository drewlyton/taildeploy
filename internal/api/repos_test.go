package api

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/drewlyton/taildeploy/internal/config"
)

// TestRepoRefsDefaultBranch drives GET /repos/{repo}/refs at the handler seam
// (the wire contract). It asserts the default branch is reported alongside the
// heads, is empty and non-fatal for a remote with no HEAD branch, that refs is
// never null, and that the error mapping is unchanged.
func TestRepoRefsDefaultBranch(t *testing.T) {
	gitAvailable(t)
	parent := t.TempDir()

	// A real source repo with one commit on "main" and one extra branch.
	mainRepo := newSourceRepo(t, parent)
	runGit(t, mainRepo, "branch", "feature/x")

	// A real but empty repo: no commits, so no HEAD branch.
	emptyRepo := filepath.Join(parent, "empty")
	if err := os.MkdirAll(emptyRepo, 0o755); err != nil {
		t.Fatal(err)
	}
	runGit(t, emptyRepo, "init", "-q")

	// A path that is not a repository at all, so the remote read fails.
	missingRepo := filepath.Join(parent, "no", "such", "repo")

	cases := []struct {
		name        string
		url         string // "" leaves the repo unconfigured
		target      string // request path
		wantStatus  int
		wantDefault string
		wantRefs    []string // membership, not order
		wantNoLeak  string   // substring that must not appear in the body
	}{
		{
			name:        "refs and default both present",
			url:         mainRepo,
			target:      "/repos/app/refs",
			wantStatus:  http.StatusOK,
			wantDefault: "main",
			wantRefs:    []string{"main", "feature/x"},
		},
		{
			name:        "empty remote has an empty default and empty refs",
			url:         emptyRepo,
			target:      "/repos/app/refs",
			wantStatus:  http.StatusOK,
			wantDefault: "",
			wantRefs:    []string{},
		},
		{
			name:       "unknown repo is 404",
			url:        mainRepo,
			target:     "/repos/nope/refs",
			wantStatus: http.StatusNotFound,
		},
		{
			name:       "remote read failure is 500 and leaks neither URL nor path",
			url:        missingRepo,
			target:     "/repos/app/refs",
			wantStatus: http.StatusInternalServerError,
			wantNoLeak: "no/such/repo",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			at := newTestAPI(t, nil)
			if tc.url != "" {
				at.cfg.Repos = []config.Repo{processRepo(tc.url)}
			}

			rr := doRequest(t, at.a.Handler(), "GET", tc.target, "", nil)
			if rr.Code != tc.wantStatus {
				t.Fatalf("status = %d, want %d; body %s", rr.Code, tc.wantStatus, rr.Body.String())
			}

			switch tc.wantStatus {
			case http.StatusOK:
				var got struct {
					Refs    []string `json:"refs"`
					Default string   `json:"default"`
				}
				decodeJSON(t, rr, &got)

				if got.Refs == nil {
					t.Fatal("refs is null; want an array")
				}
				for _, want := range tc.wantRefs {
					if !slices.Contains(got.Refs, want) {
						t.Errorf("refs = %v, missing %q", got.Refs, want)
					}
				}
				if len(got.Refs) != len(tc.wantRefs) {
					t.Errorf("refs = %v, want exactly %v", got.Refs, tc.wantRefs)
				}
				if got.Default != tc.wantDefault {
					t.Errorf("default = %q, want %q", got.Default, tc.wantDefault)
				}

				// The raw body must carry both keys: "refs":[...], never
				// "refs":null, and an explicit "default" even when it is "".
				var raw map[string]json.RawMessage
				decodeJSON(t, rr, &raw)
				if string(raw["refs"]) == "null" {
					t.Error("raw refs is null; want []")
				}
				if _, ok := raw["default"]; !ok {
					t.Errorf("raw body has no default key: %s", rr.Body.String())
				}
			case http.StatusNotFound:
				assertErrorCode(t, rr, "not_found")
			case http.StatusInternalServerError:
				assertErrorCode(t, rr, "internal")
				var eb errorBody
				decodeJSON(t, rr, &eb)
				if eb.Error.Message != errInternalMessage {
					t.Errorf("500 message = %q, want the fixed %q", eb.Error.Message, errInternalMessage)
				}
				if body := rr.Body.String(); tc.wantNoLeak != "" && strings.Contains(body, tc.wantNoLeak) {
					t.Errorf("500 body leaks %q: %s", tc.wantNoLeak, body)
				}
			}
		})
	}
}
