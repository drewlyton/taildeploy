package projects

import (
	"errors"
	"testing"

	"github.com/drewlyton/taildeploy/internal/spec"
)

// TestStoreUpdateReplacesInPlace pins that Update replaces an entry without
// moving it, clears an override when the replacement omits it, refuses an
// unknown name with ErrNotFound, and refuses an invalid entry with ErrInvalid
// without touching the file.
func TestStoreUpdateReplacesInPlace(t *testing.T) {
	s := newStore(t)
	if err := s.Add(Project{Name: "first", URL: "https://example.invalid/first.git"}); err != nil {
		t.Fatal(err)
	}
	if err := s.Add(Project{Name: "second", URL: "https://example.invalid/second.git"}); err != nil {
		t.Fatal(err)
	}

	updated := Project{
		Name: "first",
		URL:  "https://example.invalid/first-v2.git",
		Run:  &spec.Run{Command: []string{"${RELEASE}/app"}},
	}
	if err := s.Update(updated); err != nil {
		t.Fatalf("Update: %v", err)
	}

	// The entry keeps its position: file order is list order, and the API's
	// management screen should not reorder on every edit.
	list, err := s.List()
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 2 || list[0].Name != "first" || list[1].Name != "second" {
		t.Fatalf("List = %+v, want [first second] in file order", list)
	}
	got, ok := s.Get("first")
	if !ok || got.URL != updated.URL || got.Run == nil || len(got.Run.Command) == 0 || got.Run.Command[0] != "${RELEASE}/app" {
		t.Fatalf("Get(first) = %+v %v, want the replaced entry", got, ok)
	}

	// A replacement with no overrides clears them: PUT is a whole-entry write,
	// not a merge.
	if err := s.Update(Project{Name: "first", URL: updated.URL}); err != nil {
		t.Fatalf("Update(clear): %v", err)
	}
	if got, _ := s.Get("first"); got.Run != nil || got.Build != nil {
		t.Fatalf("Get(first) = %+v, want no overrides", got)
	}

	if err := s.Update(Project{Name: "missing", URL: "u"}); !errors.Is(err, ErrNotFound) {
		t.Errorf("Update(missing) = %v, want ErrNotFound", err)
	}
	if err := s.Update(Project{Name: "first"}); !errors.Is(err, ErrInvalid) {
		t.Errorf("Update(no url) = %v, want ErrInvalid", err)
	}
	if err := s.Add(Project{Name: "a/b", URL: "u"}); !errors.Is(err, ErrInvalid) {
		t.Errorf("Add(slash name) = %v, want ErrInvalid", err)
	}
	// Neither rejected write may have landed.
	if got, _ := s.Get("first"); got.URL != updated.URL {
		t.Errorf("Get(first).URL = %q, want the last valid write %q", got.URL, updated.URL)
	}
}
