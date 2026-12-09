package projects

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/drewlyton/taildeploy/internal/spec"
)

func newStore(t *testing.T) *Store {
	t.Helper()
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	return s
}

func TestStoreAddGetListRemove(t *testing.T) {
	s := newStore(t)

	// An absent projects.json is an empty list, not an error.
	list, err := s.List()
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if list == nil || len(list) != 0 {
		t.Fatalf("List = %#v, want a non-nil empty slice", list)
	}
	if _, ok := s.Get("app"); ok {
		t.Error("Get(app) = true on an empty store")
	}

	app := Project{
		Name:  "app",
		URL:   "https://example.invalid/app.git",
		Build: &spec.Build{Command: []string{"npm", "ci"}},
		Run:   &spec.Run{Command: []string{"npm", "start"}, Ports: 1, Health: "/healthz"},
	}
	site := Project{Name: "site", URL: "https://example.invalid/site.git"}

	if err := s.Add(app); err != nil {
		t.Fatalf("Add(app): %v", err)
	}
	if err := s.Add(site); err != nil {
		t.Fatalf("Add(site): %v", err)
	}

	// File order is list order.
	list, err = s.List()
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(list) != 2 || list[0].Name != "app" || list[1].Name != "site" {
		t.Fatalf("List = %+v, want [app site] in file order", list)
	}

	got, ok := s.Get("app")
	if !ok {
		t.Fatal("Get(app) not found")
	}
	if got.URL != app.URL || got.Run == nil || got.Run.Command[1] != "start" {
		t.Errorf("Get(app) = %+v, want the added entry", got)
	}

	if err := s.Remove("app"); err != nil {
		t.Fatalf("Remove(app): %v", err)
	}
	if _, ok := s.Get("app"); ok {
		t.Error("Get(app) still true after Remove")
	}
	if _, err := s.List(); err != nil {
		t.Fatal(err)
	}
	if err := s.Remove("app"); !errors.Is(err, ErrNotFound) {
		t.Errorf("Remove(missing) = %v, want ErrNotFound", err)
	}
}

func TestStoreAddRejectsDuplicateAndInvalid(t *testing.T) {
	s := newStore(t)
	if err := s.Add(Project{Name: "app", URL: "https://example.invalid/app.git"}); err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		name    string
		project Project
		want    error
	}{
		{"duplicate name", Project{Name: "app", URL: "https://example.invalid/other.git"}, ErrExists},
		{"missing name", Project{URL: "https://example.invalid/app.git"}, nil},
		{"missing url", Project{Name: "nourl"}, nil},
		{"slash in name", Project{Name: "a/b", URL: "https://example.invalid/x.git"}, nil},
		{"dot name", Project{Name: "..", URL: "https://example.invalid/x.git"}, nil},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			err := s.Add(tc.project)
			if tc.want != nil {
				if !errors.Is(err, tc.want) {
					t.Fatalf("Add = %v, want %v", err, tc.want)
				}
				return
			}
			if err == nil {
				t.Fatalf("Add(%+v) = nil, want a validation error", tc.project)
			}
		})
	}

	// The rejected entries must not have been written.
	list, err := s.List()
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 || list[0].Name != "app" {
		t.Fatalf("List = %+v, want only the valid entry", list)
	}
}

// TestStorePersistsAndShape pins the on-disk shape: {"projects":[...]} with the
// optional build/run omitted when unset, and a fresh Open reading it back.
func TestStorePersistsAndShape(t *testing.T) {
	dir := t.TempDir()
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Add(Project{
		Name: "app",
		URL:  "https://example.invalid/app.git",
		Run:  &spec.Run{Command: []string{"true"}, Ports: 1},
	}); err != nil {
		t.Fatal(err)
	}

	data, err := os.ReadFile(filepath.Join(dir, "projects.json"))
	if err != nil {
		t.Fatalf("read projects.json: %v", err)
	}
	var shape struct {
		Projects []map[string]json.RawMessage `json:"projects"`
	}
	if err := json.Unmarshal(data, &shape); err != nil {
		t.Fatalf("decode projects.json: %v\n%s", err, data)
	}
	if len(shape.Projects) != 1 {
		t.Fatalf("projects = %+v, want one entry", shape.Projects)
	}
	entry := shape.Projects[0]
	for _, key := range []string{"name", "url", "run"} {
		if _, ok := entry[key]; !ok {
			t.Errorf("entry missing %q key: %s", key, data)
		}
	}
	if _, ok := entry["build"]; ok {
		t.Errorf("entry has a build key it never set: %s", data)
	}

	reopened, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	got, ok := reopened.Get("app")
	if !ok || got.URL != "https://example.invalid/app.git" {
		t.Fatalf("reopened Get(app) = %+v %v, want the persisted entry", got, ok)
	}
}

// TestEffectiveRunMergesEnv pins that env layers key by key: the project's entry
// wins over the host default's, an undeclared default key is inherited, and a
// project with no run override inherits the default's env untouched.
func TestEffectiveRunMergesEnv(t *testing.T) {
	base := spec.Run{Ports: 1, Env: map[string]string{"A": "host", "C": "host"}}

	project := Project{Name: "app", URL: "u", Run: &spec.Run{
		Command: []string{"run"},
		Env:     map[string]string{"A": "project", "B": "project"},
	}}
	got := project.EffectiveRun(base)
	want := map[string]string{"A": "project", "B": "project", "C": "host"}
	if !reflect.DeepEqual(got.Env, want) {
		t.Errorf("EffectiveRun env = %v, want %v", got.Env, want)
	}
	if !reflect.DeepEqual(got.Command, []string{"run"}) {
		t.Errorf("EffectiveRun command = %v, want the project's", got.Command)
	}
	if base.Env["A"] != "host" {
		t.Errorf("EffectiveRun mutated its base: base[A] = %q, want %q", base.Env["A"], "host")
	}

	plain := Project{Name: "plain", URL: "u"}
	if got := plain.EffectiveRun(base); !reflect.DeepEqual(got.Env, base.Env) {
		t.Errorf("EffectiveRun with no override env = %v, want the default %v", got.Env, base.Env)
	}
}
