package store

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestExpired(t *testing.T) {
	now := at(2024, 1, 10, 12, 0, 0)
	past := at(2024, 1, 9, 12, 0, 0)
	future := at(2024, 1, 11, 12, 0, 0)

	tests := []struct {
		name string
		d    Deployment
		want bool
	}{
		{"persistent is never expired", Deployment{ExpiresAt: past}, false},
		{"temporary before its expiry", Deployment{Temporary: true, TTLDays: 7, ExpiresAt: future}, false},
		{"temporary at its expiry", Deployment{Temporary: true, TTLDays: 7, ExpiresAt: now}, true},
		{"temporary past its expiry", Deployment{Temporary: true, TTLDays: 7, ExpiresAt: past}, true},
		{"temporary with no expiry is not yet expiring", Deployment{Temporary: true, TTLDays: 7}, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.d.Expired(now); got != tc.want {
				t.Errorf("Expired(%v) = %v, want %v", now, got, tc.want)
			}
		})
	}
}

// TestTemporaryRoundTrip pins that the three expiry fields survive the JSON
// record, and that a record written before they existed reads as persistent.
func TestTemporaryRoundTrip(t *testing.T) {
	s := openStore(t)
	expires := at(2024, 7, 1, 0, 0, 0)
	want := Deployment{
		Name:      "preview",
		Project:   "corp/web",
		Ref:       "feature/x",
		State:     StateLive,
		Temporary: true,
		TTLDays:   7,
		ExpiresAt: expires,
		CreatedAt: at(2024, 6, 24, 0, 0, 0),
		UpdatedAt: at(2024, 6, 24, 0, 0, 0),
	}
	if err := s.Put(want); err != nil {
		t.Fatal(err)
	}
	got, err := s.Get("preview")
	if err != nil {
		t.Fatal(err)
	}
	if got.Temporary != want.Temporary || got.TTLDays != want.TTLDays || !got.ExpiresAt.Equal(want.ExpiresAt) {
		t.Errorf("round trip: got Temporary=%v TTLDays=%d ExpiresAt=%v, want Temporary=%v TTLDays=%d ExpiresAt=%v",
			got.Temporary, got.TTLDays, got.ExpiresAt, want.Temporary, want.TTLDays, want.ExpiresAt)
	}
}

// TestLegacyRecordIsPersistent writes a record exactly as an older version
// would have (no temporary fields) and pins that it reads as a persistent
// deployment with no expiry, so existing deployments keep working untouched.
func TestLegacyRecordIsPersistent(t *testing.T) {
	dir := t.TempDir()
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	legacy := `{"name":"old","project":"corp/web","ref":"main","commit":"abc","state":"live","build":{},"run":{"ports":1},"ephemeral":true,"url":"https://old.example.ts.net","ports":[20000],"tracked":true,"created_at":"2024-01-01T00:00:00Z","updated_at":"2024-01-01T00:00:00Z","built_at":"2024-01-01T00:00:00Z"}` + "\n"
	if err := os.MkdirAll(filepath.Join(dir, "old"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "old", "deployment.json"), []byte(legacy), 0o644); err != nil {
		t.Fatal(err)
	}
	got, err := s.Get("old")
	if err != nil {
		t.Fatal(err)
	}
	if got.Temporary || got.TTLDays != 0 || !got.ExpiresAt.IsZero() {
		t.Errorf("legacy record read as Temporary=%v TTLDays=%d ExpiresAt=%v; want a persistent, no-expiry record",
			got.Temporary, got.TTLDays, got.ExpiresAt)
	}
	if got.Expired(time.Now()) {
		t.Error("legacy record reported expired; existing records must be treated as non-temporary")
	}
}
