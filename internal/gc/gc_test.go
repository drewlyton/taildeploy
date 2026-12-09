package gc

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/drewlyton/taildeploy/internal/build"
)

func TestPlan(t *testing.T) {
	rel := func(project, commit string, built bool) build.Release {
		return build.Release{Project: project, Commit: commit, Path: filepath.Join("/builds", project, commit), Built: built}
	}
	tests := []struct {
		name     string
		release  build.Release
		refered  bool
		building bool
		want     string // "" means keep
	}{
		{"complete and referenced is kept", rel("app", "a", true), true, false, ""},
		{"complete and unreferenced is collected", rel("app", "a", true), false, false, ReasonUnreferenced},
		{"incomplete is collected even when referenced", rel("app", "a", false), true, false, ReasonIncomplete},
		{"incomplete and unreferenced is collected", rel("app", "a", false), false, false, ReasonIncomplete},
		{"a build in flight is never touched", rel("app", "a", false), false, true, ""},
		{"a build in flight wins over unreferenced", rel("app", "a", true), false, true, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			refs := Refs{
				Referenced: func(string, string) bool { return tt.refered },
				Building:   func(string, string) bool { return tt.building },
			}
			got := Plan([]build.Release{tt.release}, refs)
			if tt.want == "" {
				if len(got) != 0 {
					t.Fatalf("Plan = %v, want the release kept", got)
				}
				return
			}
			if len(got) != 1 || got[0].Reason != tt.want {
				t.Fatalf("Plan = %v, want one decision with reason %q", got, tt.want)
			}
		})
	}
}

func TestSweep(t *testing.T) {
	builds := t.TempDir()
	trash := filepath.Join(t.TempDir(), "trash")
	mk := func(project, commit string, built bool, body string) {
		t.Helper()
		root := filepath.Join(builds, project, commit)
		if err := os.MkdirAll(root, 0o755); err != nil {
			t.Fatal(err)
		}
		if built {
			if err := os.WriteFile(filepath.Join(root, ".built"), nil, 0o644); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.WriteFile(filepath.Join(root, "payload"), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	mk("app", "live", true, "live")
	mk("app", "old", true, strings.Repeat("x", 512))
	mk("app", "half", false, "half")
	mk("other", "keep", true, "keep")
	mk("solo", "only", true, "solo")

	refs := Refs{Referenced: func(project, commit string) bool {
		return (project == "app" && commit == "live") || (project == "other" && commit == "keep")
	}}
	var logs []string
	res, err := Sweep(builds, trash, refs, func(format string, a ...any) {
		logs = append(logs, fmt.Sprintf(format, a...))
	})
	if err != nil {
		t.Fatalf("Sweep: %v", err)
	}
	if res.Scanned != 5 {
		t.Errorf("Scanned = %d, want 5", res.Scanned)
	}
	if res.Deleted != 3 {
		t.Errorf("Deleted = %d, want 3", res.Deleted)
	}
	if res.Freed <= 0 {
		t.Errorf("Freed = %d, want > 0", res.Freed)
	}

	for _, keep := range []string{"app/live", "other/keep"} {
		if _, err := os.Stat(filepath.Join(builds, keep)); err != nil {
			t.Errorf("referenced release %s was removed: %v", keep, err)
		}
	}
	for _, gone := range []string{"app/old", "app/half", "solo/only"} {
		if _, err := os.Stat(filepath.Join(builds, gone)); !os.IsNotExist(err) {
			t.Errorf("collectable release %s survived (stat err = %v)", gone, err)
		}
	}
	// The emptied project directory goes with its last release.
	if _, err := os.Stat(filepath.Join(builds, "solo")); !os.IsNotExist(err) {
		t.Errorf("empty project dir survived (stat err = %v)", err)
	}
	// Trash is finalized, not left behind.
	if _, err := os.Stat(trash); !os.IsNotExist(err) {
		t.Errorf("trash dir survived the sweep (stat err = %v)", err)
	}
	if len(logs) == 0 || !strings.Contains(strings.Join(logs, "\n"), "released 3 of 5") {
		t.Errorf("logs = %v, want a summary line", logs)
	}
}

func TestSweepRemovesScratchFromKeptRelease(t *testing.T) {
	builds := t.TempDir()
	trash := filepath.Join(t.TempDir(), "trash")
	root := filepath.Join(builds, "app", "live")
	scratch := filepath.Join(root, build.ScratchDirName)
	if err := os.MkdirAll(scratch, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, ".built"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(scratch, "junk"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}

	refs := Refs{Referenced: func(string, string) bool { return true }}
	if _, err := Sweep(builds, trash, refs, nil); err != nil {
		t.Fatalf("Sweep: %v", err)
	}
	if _, err := os.Stat(scratch); !os.IsNotExist(err) {
		t.Errorf("leftover scratch survived (stat err = %v)", err)
	}
	if _, err := os.Stat(filepath.Join(root, ".built")); err != nil {
		t.Errorf("referenced release was removed: %v", err)
	}
}

func TestSweepFinishesInterruptedDelete(t *testing.T) {
	builds := t.TempDir()
	trash := filepath.Join(t.TempDir(), "trash")
	// A release a previous sweep already renamed into trash but did not remove.
	stale := filepath.Join(trash, "app", "old")
	if err := os.MkdirAll(stale, 0o755); err != nil {
		t.Fatal(err)
	}

	if _, err := Sweep(builds, trash, Refs{}, nil); err != nil {
		t.Fatalf("Sweep: %v", err)
	}
	if _, err := os.Stat(stale); !os.IsNotExist(err) {
		t.Errorf("stale trash survived (stat err = %v)", err)
	}
}

func TestRemoveRefusesOutsideBuildsDir(t *testing.T) {
	builds := t.TempDir()
	outside := filepath.Join(t.TempDir(), "app", "x")
	if err := os.MkdirAll(outside, 0o755); err != nil {
		t.Fatal(err)
	}
	r := build.Release{Project: "app", Commit: "x", Path: outside}
	if _, err := remove(builds, filepath.Join(t.TempDir(), "trash"), r); err == nil {
		t.Fatal("remove accepted a path outside the builds dir")
	}
	if _, err := os.Stat(outside); err != nil {
		t.Errorf("a path outside the builds dir was modified: %v", err)
	}
}

func TestHumanBytes(t *testing.T) {
	tests := []struct {
		in   int64
		want string
	}{
		{0, "0 B"},
		{512, "512 B"},
		{1024, "1.0 KiB"},
		{1536, "1.5 KiB"},
		{1024 * 1024, "1.0 MiB"},
		{3 * 1024 * 1024 * 1024, "3.0 GiB"},
	}
	for _, tt := range tests {
		if got := HumanBytes(tt.in); got != tt.want {
			t.Errorf("HumanBytes(%d) = %q, want %q", tt.in, got, tt.want)
		}
	}
}
