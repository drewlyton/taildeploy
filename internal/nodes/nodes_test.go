package nodes

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/drewlyton/taildeploy/internal/units"
)

// fakeUnits is the fake units.Manager the node tests drive. It records what
// was asked of it and returns scripted journal lines, so no systemd and no
// tailnet is involved.
type fakeUnits struct {
	runNodeCalled bool
	runNodeErr    error

	journalLines []string
	journalErr   error
	journalCalls []string // unit named in each Journal call
	journalN     []int    // lines argument of each Journal call

	active      bool
	activeErr   error
	activeCalls []string

	stopped []string
}

var _ units.Manager = (*fakeUnits)(nil)

func (f *fakeUnits) RunNode(ctx context.Context, s units.NodeSpec) error {
	f.runNodeCalled = true
	return f.runNodeErr
}

func (f *fakeUnits) RunApp(ctx context.Context, s units.AppSpec) error { return nil }

func (f *fakeUnits) Stop(ctx context.Context, unit string) error {
	f.stopped = append(f.stopped, unit)
	return nil
}

func (f *fakeUnits) Restart(ctx context.Context, unit string) error { return nil }

func (f *fakeUnits) Follow(ctx context.Context, unit string, tail int, sink func(string) error) error {
	return nil
}

func (f *fakeUnits) Active(ctx context.Context, unit string) (bool, error) {
	f.activeCalls = append(f.activeCalls, unit)
	return f.active, f.activeErr
}

func (f *fakeUnits) Journal(ctx context.Context, unit string, lines int) ([]string, error) {
	f.journalCalls = append(f.journalCalls, unit)
	f.journalN = append(f.journalN, lines)
	return f.journalLines, f.journalErr
}

func (f *fakeUnits) JournalUnit(ctx context.Context, unit string, lines int) ([]string, error) {
	return nil, nil
}

func (f *fakeUnits) Listeners(ctx context.Context, unit string) ([]int, error) { return nil, nil }

func TestParseReady(t *testing.T) {
	for _, tc := range []struct {
		name     string
		lines    []string
		wantURL  string
		wantTags []string
		wantErr  error
	}{
		{
			name:    "url only",
			lines:   []string{"ready: https://myapp-main.tail.ts.net"},
			wantURL: "https://myapp-main.tail.ts.net",
		},
		{
			name:    "tags only",
			lines:   []string{"tags: a,b c"},
			wantErr: ErrNotReady,
		},
		{
			name:     "both with comma and space separators",
			lines:    []string{"ready: https://x.tail.ts.net", "tags: a,b c"},
			wantURL:  "https://x.tail.ts.net",
			wantTags: []string{"a", "b", "c"},
		},
		{
			name:     "tssp-real format: two spaces and comma-space",
			lines:    []string{"ready: https://x.tail.ts.net", "tags:  tag:preview, tag:team"},
			wantURL:  "https://x.tail.ts.net",
			wantTags: []string{"tag:preview", "tag:team"},
		},
		{
			name:    "neither",
			lines:   []string{"still starting", "noise"},
			wantErr: ErrNotReady,
		},
		{
			name:    "junk lines ignored",
			lines:   []string{"some prefixed log", "ready: https://x.tail.ts.net", "trailing junk"},
			wantURL: "https://x.tail.ts.net",
		},
		{
			name:     "whitespace and empty tokens around tags",
			lines:    []string{"ready: https://x", "tags:  a,, b , c "},
			wantURL:  "https://x",
			wantTags: []string{"a", "b", "c"},
		},
		{
			name:    "ready with trailing junk ignored",
			lines:   []string{"ready: ", "tags: only"},
			wantErr: ErrNotReady,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ParseReady(tc.lines)
			if tc.wantErr != nil {
				if !errors.Is(err, tc.wantErr) {
					t.Fatalf("ParseReady() err = %v, want %v", err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("ParseReady() err = %v, want nil", err)
			}
			if got.URL != tc.wantURL {
				t.Errorf("URL = %q, want %q", got.URL, tc.wantURL)
			}
			if len(got.Tags) == 0 && len(tc.wantTags) == 0 {
				return
			}
			if !reflect.DeepEqual(got.Tags, tc.wantTags) {
				t.Errorf("Tags = %v, want %v", got.Tags, tc.wantTags)
			}
		})
	}
}

func TestParseTags(t *testing.T) {
	for _, tc := range []struct {
		name  string
		lines []string
		want  []string
	}{
		{"comma and space", []string{"ready: https://n.ts.net", "tags:  tag:a, tag:b"}, []string{"tag:a", "tag:b"}},
		{"single", []string{"tags:  tag:dev-preview"}, []string{"tag:dev-preview"}},
		{"no tags line", []string{"ready: https://n.ts.net"}, nil},
		{"empty tags line", []string{"tags: "}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := ParseTags(tc.lines); !reflect.DeepEqual(got, tc.want) {
				t.Errorf("ParseTags(%v) = %v, want %v", tc.lines, got, tc.want)
			}
		})
	}
}

func TestCheckTag(t *testing.T) {
	for _, tc := range []struct {
		name       string
		configured string
		applied    []string
		wantErr    error
		namesTag   bool
	}{
		{"match", "tag:a", []string{"tag:a", "tag:b"}, nil, false},
		{"mismatch", "tag:a", []string{"tag:b"}, ErrTagMismatch, true},
		{"empty configured", "", nil, nil, false},
		{"empty applied", "tag:a", nil, ErrTagMismatch, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := CheckTag(tc.configured, tc.applied)
			if tc.wantErr == nil {
				if err != nil {
					t.Fatalf("CheckTag() = %v, want nil", err)
				}
				return
			}
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("CheckTag() = %v, want %v", err, tc.wantErr)
			}
			if tc.namesTag && !strings.Contains(err.Error(), tc.configured) {
				t.Errorf("CheckTag() err %q does not name %q", err, tc.configured)
			}
		})
	}
}

func TestUpFindsURL(t *testing.T) {
	f := &fakeUnits{
		journalLines: []string{
			"tsnet: up",
			"ready: https://myapp-main.tail.ts.net",
			"tags:  tag:preview",
		},
	}
	m := New(f, 5*time.Second)

	ready, err := m.Up(context.Background(), Spec{
		Deployment:  "myapp",
		Name:        "myapp-main",
		Port:        32100,
		StateDir:    "/s/nodes/myapp-main",
		AuthKeyFile: "/k",
		Tag:         "tag:preview",
	})
	if err != nil {
		t.Fatalf("Up: %v", err)
	}
	if !f.runNodeCalled {
		t.Error("Up did not call RunNode")
	}
	if ready.URL != "https://myapp-main.tail.ts.net" {
		t.Errorf("URL = %q, want %q", ready.URL, "https://myapp-main.tail.ts.net")
	}
	if !reflect.DeepEqual(ready.Tags, []string{"tag:preview"}) {
		t.Errorf("Tags = %v, want [tag:preview]", ready.Tags)
	}
	if len(f.journalCalls) == 0 || f.journalCalls[0] != "taildeploy-myapp-node" {
		t.Errorf("Journal queried for %v, want taildeploy-myapp-node", f.journalCalls)
	}
	if len(f.journalN) == 0 || f.journalN[0] <= 0 {
		t.Errorf("Journal requested %v lines, want a positive bounded tail", f.journalN)
	}
}

func TestUpNeverReady(t *testing.T) {
	f := &fakeUnits{journalLines: []string{"still starting"}}
	m := New(f, 50*time.Millisecond)

	start := time.Now()
	_, err := m.Up(context.Background(), Spec{Deployment: "myapp", Name: "n", Port: 1, StateDir: "/s", AuthKeyFile: "/k"})
	if !errors.Is(err, ErrNotReady) {
		t.Fatalf("Up() = %v, want ErrNotReady", err)
	}
	if d := time.Since(start); d > 2*time.Second {
		t.Fatalf("Up took %v to give up; want ~50ms", d)
	}
}

func TestUpDoesNotSynthesiseURL(t *testing.T) {
	// A URL-looking line without the "ready: " prefix must not be taken as
	// the URL, and tags alone must not satisfy readiness either.
	for _, tc := range []struct {
		name  string
		lines []string
	}{
		{"no ready prefix", []string{"https://fabricated.example.ts.net"}},
		{"tags only", []string{"tags: tag:preview"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := &fakeUnits{journalLines: tc.lines}
			m := New(f, 50*time.Millisecond)
			_, err := m.Up(context.Background(), Spec{Deployment: "myapp", Name: "n", Port: 1, StateDir: "/s", AuthKeyFile: "/k"})
			if !errors.Is(err, ErrNotReady) {
				t.Fatalf("Up() = %v, want ErrNotReady (no URL may be synthesised)", err)
			}
		})
	}
}

func TestUpZeroTimeoutDefaults(t *testing.T) {
	f := &fakeUnits{journalLines: []string{"ready: https://x.tail.ts.net"}}
	m := New(f, 0)
	ready, err := m.Up(context.Background(), Spec{Deployment: "myapp", Name: "n", Port: 1, StateDir: "/s", AuthKeyFile: "/k"})
	if err != nil {
		t.Fatalf("Up: %v", err)
	}
	if ready.URL != "https://x.tail.ts.net" {
		t.Errorf("URL = %q, want https://x.tail.ts.net", ready.URL)
	}
}

func TestUpRunNodeError(t *testing.T) {
	f := &fakeUnits{runNodeErr: errors.New("boom")}
	m := New(f, time.Second)
	if _, err := m.Up(context.Background(), Spec{Deployment: "myapp"}); err == nil {
		t.Fatal("Up with RunNode error: want error, got nil")
	}
}

func TestDownStopsNodeUnit(t *testing.T) {
	f := &fakeUnits{}
	m := New(f, time.Second)
	if err := m.Down(context.Background(), Spec{Deployment: "myapp", Name: "n", Port: 1, StateDir: "/s", AuthKeyFile: "/k"}); err != nil {
		t.Fatalf("Down: %v", err)
	}
	if !reflect.DeepEqual(f.stopped, []string{"taildeploy-myapp-node"}) {
		t.Errorf("stopped = %v, want [taildeploy-myapp-node]", f.stopped)
	}
}

func TestActiveProxies(t *testing.T) {
	f := &fakeUnits{active: true}
	m := New(f, time.Second)
	ok, err := m.Active(context.Background(), Spec{Deployment: "myapp", Name: "n", Port: 1, StateDir: "/s", AuthKeyFile: "/k"})
	if err != nil {
		t.Fatalf("Active: %v", err)
	}
	if !ok {
		t.Error("Active = false, want true")
	}
	if !reflect.DeepEqual(f.activeCalls, []string{"taildeploy-myapp-node"}) {
		t.Errorf("Active queried for %v, want taildeploy-myapp-node", f.activeCalls)
	}
}

func TestTagsReadsRunningNode(t *testing.T) {
	f := &fakeUnits{journalLines: []string{"ready: https://n.ts.net", "tags:  tag:dev-preview"}}
	m := New(f, time.Second)
	tags, err := m.Tags(context.Background(), Spec{Deployment: "myapp", Name: "n", Port: 1, StateDir: "/s", AuthKeyFile: "/k"})
	if err != nil {
		t.Fatalf("Tags: %v", err)
	}
	if !reflect.DeepEqual(tags, []string{"tag:dev-preview"}) {
		t.Errorf("Tags = %v, want [tag:dev-preview]", tags)
	}
	if !reflect.DeepEqual(f.journalCalls, []string{"taildeploy-myapp-node"}) {
		t.Errorf("Journal queried for %v, want taildeploy-myapp-node", f.journalCalls)
	}
}
