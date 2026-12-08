package store

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/drewlyton/taildeploy/internal/spec"
)

func openStore(t *testing.T) *Store {
	t.Helper()
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func at(year int, month time.Month, day, hour, min, sec int) time.Time {
	return time.Date(year, month, day, hour, min, sec, 0, time.UTC)
}

func TestPutGetRoundTrip(t *testing.T) {
	s := openStore(t)

	tests := []Deployment{
		{
			Name:      "web",
			Repo:      "corp/web",
			Ref:       "main",
			Commit:    "deadbeefcafef00d",
			Kind:      "process",
			State:     StateLive,
			Build:     spec.Build{Command: []string{"npm", "ci"}, Before: []string{"echo", "hi"}, Output: "dist"},
			Run:       spec.Run{Command: []string{"node", "server.mjs"}, Ports: 2, Health: "/healthz"},
			Ephemeral: false,
			URL:       "https://web.example.ts.net",
			Ports:     []int{20000, 20001},
			Tag:       "tag:preview",
			Tracked:   true,
			Error:     "",
			CreatedAt: at(2024, 1, 2, 3, 4, 5),
			UpdatedAt: at(2024, 2, 3, 4, 5, 6),
			BuiltAt:   at(2024, 3, 4, 5, 6, 7),
		},
		{
			Name:      "api",
			Repo:      "corp/api",
			Ref:       "v1.2.3",
			Commit:    "",
			Kind:      "static",
			State:     StateFailed,
			URL:       "",
			Ports:     []int{20002},
			Tag:       "",
			Tracked:   false,
			Error:     "build failed: exit status 2",
			CreatedAt: at(2024, 4, 5, 6, 7, 8),
			UpdatedAt: at(2024, 5, 6, 7, 8, 9),
			BuiltAt:   at(2024, 6, 7, 8, 9, 10),
		},
	}

	for _, want := range tests {
		if err := s.Put(want); err != nil {
			t.Fatalf("Put(%q): %v", want.Name, err)
		}
		got, err := s.Get(want.Name)
		if err != nil {
			t.Fatalf("Get(%q): %v", want.Name, err)
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("Get(%q) round trip:\n got %+v\nwant %+v", want.Name, got, want)
		}
	}
}

func TestGetNotFound(t *testing.T) {
	s := openStore(t)
	if _, err := s.Get("missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Get(missing) = %v, want ErrNotFound", err)
	}
}

func TestListSortedAndNeverNil(t *testing.T) {
	s := openStore(t)

	// An empty store lists an empty slice, not nil.
	got, err := s.List()
	if err != nil {
		t.Fatal(err)
	}
	if got == nil {
		t.Fatal("List() returned nil for an empty store")
	}
	if len(got) != 0 {
		t.Fatalf("List() on empty store = %d records, want 0", len(got))
	}

	for _, name := range []string{"zeta", "alpha", "mike"} {
		if err := s.Put(Deployment{Name: name, State: StateStopped}); err != nil {
			t.Fatalf("Put(%q): %v", name, err)
		}
	}

	got, err = s.List()
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"alpha", "mike", "zeta"}
	if len(got) != len(want) {
		t.Fatalf("List() = %d records, want %d", len(got), len(want))
	}
	for i := range want {
		if got[i].Name != want[i] {
			t.Errorf("List()[%d].Name = %q, want %q", i, got[i].Name, want[i])
		}
	}
}

func TestUpdateRereads(t *testing.T) {
	s := openStore(t)
	if err := s.Put(Deployment{
		Name:      "web",
		URL:       "first",
		State:     StateBuilding,
		CreatedAt: at(2024, 1, 2, 3, 4, 5),
	}); err != nil {
		t.Fatal(err)
	}

	// One actor changes the URL on disk.
	if _, err := s.Update("web", false, func(d *Deployment) error {
		d.URL = "second"
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	// A second actor, acting with stale knowledge, updates only the state. If
	// Update did not re-read under the lock, it would resurrect URL "first".
	seen := ""
	if _, err := s.Update("web", false, func(d *Deployment) error {
		seen = d.URL
		d.State = StateLive
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	if seen != "second" {
		t.Errorf("Update fn saw URL %q, want %q (must re-read under the lock)", seen, "second")
	}

	got, err := s.Get("web")
	if err != nil {
		t.Fatal(err)
	}
	if got.URL != "second" {
		t.Errorf("URL = %q, want %q (stale caller clobbered a concurrent write)", got.URL, "second")
	}
	if got.State != StateLive {
		t.Errorf("State = %q, want %q", got.State, StateLive)
	}

	// The lock file Update creates is a plain file, not a deployment.
	list, err := s.List()
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 || list[0].Name != "web" {
		t.Errorf("List() = %+v, want exactly [web]", list)
	}
}

func TestUpdateTerminalGuard(t *testing.T) {
	for _, terminal := range []State{StateFailed, StateStopped} {
		t.Run(string(terminal), func(t *testing.T) {
			s := openStore(t)
			if err := s.Put(Deployment{
				Name:      "web",
				State:     terminal,
				CreatedAt: at(2024, 1, 2, 3, 4, 5),
			}); err != nil {
				t.Fatal(err)
			}

			// Without force, a transition back to a non-terminal state is
			// refused and nothing is written.
			called := false
			_, err := s.Update("web", false, func(d *Deployment) error {
				called = true
				d.State = StateLive
				return nil
			})
			if !errors.Is(err, ErrTerminal) {
				t.Fatalf("Update() = %v, want ErrTerminal", err)
			}
			if !called {
				t.Fatal("fn was not invoked")
			}
			got, err := s.Get("web")
			if err != nil {
				t.Fatal(err)
			}
			if got.State != terminal {
				t.Errorf("record changed to %q despite ErrTerminal", got.State)
			}

			// Terminal-to-terminal is an allowed transition without force.
			if _, err := s.Update("web", false, func(d *Deployment) error {
				d.State = StateStopped
				return nil
			}); err != nil {
				t.Fatalf("terminal -> terminal: %v", err)
			}

			// Terminal-to-terminal wrote.
			got, err = s.Get("web")
			if err != nil {
				t.Fatal(err)
			}
			if got.State != StateStopped {
				t.Errorf("terminal -> terminal: state = %q, want stopped", got.State)
			}

			// force allows the transition back to non-terminal.
			if _, err := s.Update("web", true, func(d *Deployment) error {
				d.State = StateLive
				return nil
			}); err != nil {
				t.Fatalf("force: %v", err)
			}
			got, err = s.Get("web")
			if err != nil {
				t.Fatal(err)
			}
			if got.State != StateLive {
				t.Errorf("force did not apply: state = %q, want live", got.State)
			}
		})
	}
}

func TestUpdateNotFound(t *testing.T) {
	s := openStore(t)

	called := false
	_, err := s.Update("missing", false, func(d *Deployment) error {
		called = true
		return nil
	})
	if !errors.Is(err, ErrNotFound) {
		t.Fatalf("Update(missing) = %v, want ErrNotFound", err)
	}
	if called {
		t.Fatal("fn was invoked for a missing record")
	}
}

func TestUpdatePreservesCreatedAt(t *testing.T) {
	s := openStore(t)
	created := at(2024, 5, 6, 7, 8, 9)
	updated := at(2024, 6, 7, 8, 9, 10)
	built := at(2024, 7, 8, 9, 10, 11)

	if err := s.Put(Deployment{Name: "web", State: StateBuilding, CreatedAt: created}); err != nil {
		t.Fatal(err)
	}

	got, err := s.Update("web", false, func(d *Deployment) error {
		d.State = StateLive
		d.CreatedAt = updated // a caller must not be able to rewrite first-write metadata
		d.UpdatedAt = updated
		d.BuiltAt = built
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if !got.CreatedAt.Equal(created) {
		t.Errorf("returned CreatedAt = %v, want %v (preserved)", got.CreatedAt, created)
	}
	if !got.UpdatedAt.Equal(updated) {
		t.Errorf("returned UpdatedAt = %v, want %v", got.UpdatedAt, updated)
	}
	if !got.BuiltAt.Equal(built) {
		t.Errorf("returned BuiltAt = %v, want %v", got.BuiltAt, built)
	}

	again, err := s.Get("web")
	if err != nil {
		t.Fatal(err)
	}
	if !again.CreatedAt.Equal(created) {
		t.Errorf("on-disk CreatedAt = %v, want %v (preserved)", again.CreatedAt, created)
	}
}

func TestDelete(t *testing.T) {
	s := openStore(t)
	if err := s.Put(Deployment{Name: "web"}); err != nil {
		t.Fatal(err)
	}
	if err := s.Delete("web"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Get("web"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Get after Delete = %v, want ErrNotFound", err)
	}
	if err := s.Delete("web"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Delete(web) again = %v, want ErrNotFound", err)
	}

	list, err := s.List()
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 0 {
		t.Errorf("List after Delete = %+v, want empty", list)
	}
}

func TestNameValidation(t *testing.T) {
	s := openStore(t)

	tests := []struct {
		label string
		name  string
	}{
		{"empty", ""},
		{"dot", "."},
		{"dotdot", ".."},
		{"slash", "/"},
		{"nested", "a/b"},
		{"double-slash", "a//b"},
		{"traversal", "../secret"},
		{"traversal-nested", "a/../b"},
	}

	for _, tc := range tests {
		t.Run(tc.label, func(t *testing.T) {
			if _, err := s.Get(tc.name); err == nil {
				t.Errorf("Get(%q) = nil error, want rejection", tc.name)
			}
			if err := s.Put(Deployment{Name: tc.name}); err == nil {
				t.Errorf("Put(%q) = nil error, want rejection", tc.name)
			}
			if err := s.Delete(tc.name); err == nil {
				t.Errorf("Delete(%q) = nil error, want rejection", tc.name)
			}
			called := false
			if _, err := s.Update(tc.name, false, func(d *Deployment) error {
				called = true
				return nil
			}); err == nil {
				t.Errorf("Update(%q) = nil error, want rejection", tc.name)
			}
			if called {
				t.Errorf("Update(%q) invoked fn for an invalid name", tc.name)
			}
		})
	}
}

func TestValidNameBoundaries(t *testing.T) {
	s := openStore(t)
	// Only ".", "..", empty, and "/" are rejected; everything else is a valid
	// single path element.
	for _, name := range []string{"a", "0", "a.b", "a..b", "...", "a-b_c", "v1-2-3"} {
		if err := s.Put(Deployment{Name: name}); err != nil {
			t.Errorf("Put(%q) rejected a valid name: %v", name, err)
		}
		if _, err := s.Get(name); err != nil {
			t.Errorf("Get(%q) rejected a valid name: %v", name, err)
		}
	}
}

func TestRecordNameMismatch(t *testing.T) {
	s := openStore(t)

	// Plant a record whose Name disagrees with its directory.
	dir := filepath.Join(s.dir, "real")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	payload := `{"name": "other", "state": "live"}`
	if err := os.WriteFile(filepath.Join(dir, recordName), []byte(payload), 0o600); err != nil {
		t.Fatal(err)
	}

	if _, err := s.Get("real"); err == nil {
		t.Error("Get accepted a record whose Name disagrees with its path")
	}
	if _, err := s.List(); err == nil {
		t.Error("List accepted a record whose Name disagrees with its path")
	}
}

func TestRecordsPersistAcrossOpen(t *testing.T) {
	dir := t.TempDir()

	s1, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := s1.Put(Deployment{Name: "web", State: StateLive, URL: "https://web.example.ts.net"}); err != nil {
		t.Fatal(err)
	}

	s2, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	got, err := s2.Get("web")
	if err != nil {
		t.Fatal(err)
	}
	if got.State != StateLive || got.URL != "https://web.example.ts.net" {
		t.Errorf("record did not survive reopen: %+v", got)
	}
}

func TestConcurrentPutDistinctNames(t *testing.T) {
	s := openStore(t)

	const n = 32
	errs := make(chan error, n)
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			name := fmt.Sprintf("deploy-%03d", i)
			errs <- s.Put(Deployment{Name: name, State: StateBuilding})
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatalf("concurrent Put: %v", err)
		}
	}

	got, err := s.List()
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != n {
		t.Fatalf("List after concurrent Put = %d records, want %d", len(got), n)
	}
	for i, name := range got {
		want := fmt.Sprintf("deploy-%03d", i)
		if name.Name != want {
			t.Errorf("List()[%d].Name = %q, want %q (not sorted?)", i, name.Name, want)
		}
	}
}

func TestConcurrentUpdateNoLostUpdates(t *testing.T) {
	s := openStore(t)
	if err := s.Put(Deployment{Name: "counter", Commit: "0", State: StateBuilding}); err != nil {
		t.Fatal(err)
	}

	const n = 40
	errs := make(chan error, n)
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := s.Update("counter", false, func(d *Deployment) error {
				v, err := strconv.Atoi(d.Commit)
				if err != nil {
					return err
				}
				d.Commit = strconv.Itoa(v + 1)
				return nil
			})
			errs <- err
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatalf("concurrent Update: %v", err)
		}
	}

	got, err := s.Get("counter")
	if err != nil {
		t.Fatal(err)
	}
	if got.Commit != strconv.Itoa(n) {
		t.Errorf("Commit = %q, want %q (lost updates under concurrency)", got.Commit, strconv.Itoa(n))
	}
}
