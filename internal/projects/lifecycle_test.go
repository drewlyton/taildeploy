package projects

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// TestProjectLifecycleDefaults pins that a project's lifecycle defaults
// round-trip through the file, that an undeclared default is omitted (so
// "inherit the constant" stays distinguishable from an explicit false), and
// that a negative lifetime is an invalid entry.
func TestProjectLifecycleDefaults(t *testing.T) {
	s := newStore(t)
	ephemeral, temporary := false, true
	p := Project{
		Name:      "app",
		URL:       "https://example.invalid/app.git",
		Ephemeral: &ephemeral,
		Temporary: &temporary,
		TTLDays:   30,
	}
	if err := s.Add(p); err != nil {
		t.Fatalf("Add: %v", err)
	}
	got, ok := s.Get("app")
	if !ok {
		t.Fatal("Get(app) not found")
	}
	if got.Ephemeral == nil || *got.Ephemeral != false {
		t.Errorf("Ephemeral = %v, want an explicit false", got.Ephemeral)
	}
	if got.Temporary == nil || *got.Temporary != true || got.TTLDays != 30 {
		t.Errorf("Temporary/TTLDays = %v/%d, want true/30", got.Temporary, got.TTLDays)
	}

	if err := s.Add(Project{Name: "bad", URL: "u", TTLDays: -1}); !errors.Is(err, ErrInvalid) {
		t.Errorf("Add(negative ttl) = %v, want ErrInvalid", err)
	}

	data, err := json.Marshal(Project{Name: "plain", URL: "u"})
	if err != nil {
		t.Fatal(err)
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"ephemeral", "temporary", "ttl_days"} {
		if _, ok := raw[k]; ok {
			t.Errorf("an unset %q was written: %s", k, data)
		}
	}
}

// TestOpenRefusesLegacyState pins the no-migration break: a pre-rename
// repos.json is a hard error, not an ignored file, so a stale state directory
// cannot present an empty project list while old deployment records stay
// behind. There is no compatibility read to fall back to.
func TestOpenRefusesLegacyState(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "repos.json"), []byte(`{"repos":[]}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(dir); err == nil {
		t.Fatal("Open with a legacy repos.json = nil, want an error")
	}
}
