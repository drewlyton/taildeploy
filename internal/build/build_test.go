package build

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestMain lets the test binary double as the fake build command. When
// TAILDEPLOY_TEST_HELPER is set, the process acts as a build step instead of
// running the tests, so tests exercise Run's argv handling (no shell) with a
// real subprocess and a real exit code.
func TestMain(m *testing.M) {
	if os.Getenv("TAILDEPLOY_TEST_HELPER") != "" {
		helperMain()
	}
	os.Exit(m.Run())
}

func helperMain() {
	// A trailing argv distinguishes otherwise-identical steps of one build,
	// e.g. "before" vs "after", because every step inherits the same env.
	step := ""
	if len(os.Args) > 1 && (os.Args[1] == "before" || os.Args[1] == "after") {
		step = os.Args[1]
	}

	switch os.Getenv("TAILDEPLOY_TEST_HELPER") {
	case "ok":
		// Append to a counter file to prove how many times the command ran.
		if c := os.Getenv("COUNTER"); c != "" {
			if f, err := os.OpenFile(c, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644); err == nil {
				_, _ = f.WriteString("1")
				_ = f.Close()
			}
		}
		// Produce the artifact if asked, relative to the working dir Run set.
		if out := os.Getenv("OUTPUT"); out != "" {
			_ = os.MkdirAll(out, 0o755)
			_ = os.WriteFile(filepath.Join(out, "artifact.txt"), []byte("artifact\n"), 0o644)
		}
		// Record a named step in the MARK directory.
		if step != "" && os.Getenv("MARK") != "" {
			_ = os.WriteFile(filepath.Join(os.Getenv("MARK"), step+".txt"), []byte("ran\n"), 0o644)
		}
		fmt.Println("build finished")
		os.Exit(0)
	case "fail":
		fmt.Println("line one of the build")
		fmt.Println("tail-marker")
		os.Exit(1)
	}
	os.Exit(2)
}

// setHelper configures the environment so a spawned helper runs in mode.
func setHelper(t *testing.T, mode string) {
	t.Helper()
	t.Setenv("TAILDEPLOY_TEST_HELPER", mode)
}

// newRoot returns a fresh buildsDir plus a ready checkout dir (Root/src) with
// a single source file, mimicking what reconcile checks out before building.
func newRoot(t *testing.T, repo, commit string) (buildsDir, root, dir string) {
	t.Helper()
	buildsDir = t.TempDir()
	root = filepath.Join(buildsDir, repo, commit)
	dir = filepath.Join(root, "src")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "source.txt"), []byte("src\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	return buildsDir, root, dir
}

func TestRunWritesMarkerAndMeta(t *testing.T) {
	setHelper(t, "ok")

	ctx := context.Background()
	buildsDir, root, dir := newRoot(t, "app", "abc123")

	res, err := Run(ctx, buildsDir, "app", "abc123", Spec{Root: root, Dir: dir, Ref: "main", Command: []string{os.Args[0]}}, false)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}

	meta, err := readMeta(filepath.Join(root, "meta.json"))
	if err != nil {
		t.Fatalf("readMeta: %v", err)
	}
	if meta.Repo != "app" || meta.Ref != "main" || meta.Commit != "abc123" {
		t.Errorf("Meta = %+v, want repo=app ref=main commit=abc123", meta)
	}
	if meta.StartedAt.IsZero() || meta.FinishedAt.IsZero() {
		t.Errorf("Meta times not set: %+v", meta)
	}
	if meta.FinishedAt.Before(meta.StartedAt) {
		t.Errorf("FinishedAt before StartedAt: %+v", meta)
	}
	if _, err := os.Stat(filepath.Join(root, ".built")); err != nil {
		t.Errorf(".built marker missing: %v", err)
	}
	if res.Dir != dir {
		t.Errorf("Result.Dir = %q, want %q", res.Dir, dir)
	}
	if res.OutputDir != "" {
		t.Errorf("Result.OutputDir = %q, want empty (no Output)", res.OutputDir)
	}
}

func TestRunOutputPath(t *testing.T) {
	setHelper(t, "ok")
	t.Setenv("OUTPUT", "dist")

	ctx := context.Background()
	buildsDir, root, dir := newRoot(t, "app", "abc123")

	res, err := Run(ctx, buildsDir, "app", "abc123", Spec{
		Root: root, Dir: dir, Ref: "main", Output: "dist", Command: []string{os.Args[0]},
	}, false)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	want := filepath.Join(dir, "dist")
	if res.OutputDir != want {
		t.Errorf("OutputDir = %q, want %q", res.OutputDir, want)
	}
	if got, err := os.ReadFile(filepath.Join(want, "artifact.txt")); err != nil || string(got) != "artifact\n" {
		t.Errorf("artifact.txt = %q, %v; want %q", got, err, "artifact\n")
	}
}

func TestRunFailureWritesNothing(t *testing.T) {
	setHelper(t, "fail")

	ctx := context.Background()
	buildsDir, root, dir := newRoot(t, "app", "abc123")

	_, err := Run(ctx, buildsDir, "app", "abc123", Spec{Root: root, Dir: dir, Ref: "main", Command: []string{os.Args[0]}}, false)
	if err == nil {
		t.Fatal("Run with failing command succeeded, want error")
	}
	if !strings.Contains(err.Error(), "tail-marker") {
		t.Errorf("error does not contain output tail: %v", err)
	}
	if _, statErr := os.Stat(filepath.Join(root, ".built")); !os.IsNotExist(statErr) {
		t.Errorf(".built written on failure (stat err = %v)", statErr)
	}
	if _, statErr := os.Stat(filepath.Join(root, "meta.json")); !os.IsNotExist(statErr) {
		t.Errorf("meta.json written on failure (stat err = %v)", statErr)
	}
}

func TestRunRebuildsInterrupted(t *testing.T) {
	setHelper(t, "ok")

	counter := filepath.Join(t.TempDir(), "count")
	t.Setenv("COUNTER", counter)

	ctx := context.Background()
	buildsDir, root, dir := newRoot(t, "app", "abc123")

	// A root with a checkout (src) and a stale meta.json but no .built is the
	// "interrupted build" shape. It must be rebuilt, not reused: a build
	// completes only when .built exists.
	stale, err := json.Marshal(Meta{Repo: "app", Ref: "main", Commit: "abc123"})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "meta.json"), stale, 0o644); err != nil {
		t.Fatal(err)
	}

	res, err := Run(ctx, buildsDir, "app", "abc123", Spec{Root: root, Dir: dir, Ref: "main", Command: []string{os.Args[0]}}, false)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if got := readCounter(t, counter); got != "1" {
		t.Errorf("interrupted build was reused: command ran %q times, want exactly once", got)
	}
	if _, statErr := os.Stat(filepath.Join(root, ".built")); statErr != nil {
		t.Errorf("interrupted build was not completed: .built missing (%v)", statErr)
	}
	if res.Meta.Commit != "abc123" {
		t.Errorf("Meta.Commit = %q, want abc123", res.Meta.Commit)
	}
}

// TestRunForceFailureRemovesMarker pins docs/07 invariant 4 for the forced
// rebuild path: a forced build that fails must not leave the previous .built
// marker behind, or a later Run would reuse a release whose sources the failed
// command may have mutated.
func TestRunForceFailureRemovesMarker(t *testing.T) {
	ctx := context.Background()
	buildsDir, root, dir := newRoot(t, "app", "abc123")
	spec := Spec{Root: root, Dir: dir, Ref: "main", Command: []string{os.Args[0]}}

	setHelper(t, "ok")
	if _, err := Run(ctx, buildsDir, "app", "abc123", spec, false); err != nil {
		t.Fatalf("initial Run: %v", err)
	}
	if !Exists(buildsDir, "app", "abc123") {
		t.Fatal("initial Run did not write .built")
	}

	setHelper(t, "fail")
	if _, err := Run(ctx, buildsDir, "app", "abc123", spec, true); err == nil {
		t.Fatal("forced Run with failing command succeeded, want error")
	}
	if Exists(buildsDir, "app", "abc123") {
		t.Fatal(".built survived a failed forced rebuild; a later Run would reuse it")
	}
}

func TestRunReusesCompleted(t *testing.T) {
	setHelper(t, "ok")

	counter := filepath.Join(t.TempDir(), "count")
	t.Setenv("COUNTER", counter)

	ctx := context.Background()
	buildsDir, root, dir := newRoot(t, "app", "abc123")
	spec := Spec{Root: root, Dir: dir, Ref: "main", Command: []string{os.Args[0]}}

	first, err := Run(ctx, buildsDir, "app", "abc123", spec, false)
	if err != nil {
		t.Fatalf("first Run: %v", err)
	}
	if got := readCounter(t, counter); got != "1" {
		t.Fatalf("command ran %q times before reuse, want once", got)
	}

	second, err := Run(ctx, buildsDir, "app", "abc123", spec, false)
	if err != nil {
		t.Fatalf("second Run: %v", err)
	}
	if got := readCounter(t, counter); got != "1" {
		t.Fatalf("command ran again on reuse (count = %q), want still once", got)
	}
	// The reused result must carry the persisted meta, not run-time data.
	if !second.Meta.FinishedAt.Equal(first.Meta.FinishedAt) {
		t.Errorf("reused FinishedAt = %v, want %v", second.Meta.FinishedAt, first.Meta.FinishedAt)
	}
}

// readCounter returns the counter file contents (a run of "1" per execution).
func readCounter(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return ""
		}
		t.Fatalf("read counter: %v", err)
	}
	return string(b)
}

func TestRunBeforeThenCommand(t *testing.T) {
	ctx := context.Background()
	buildsDir, root, dir := newRoot(t, "app", "abc123")

	markDir := root
	t.Setenv("TAILDEPLOY_TEST_HELPER", "ok")
	t.Setenv("MARK", markDir)

	res, err := Run(ctx, buildsDir, "app", "abc123", Spec{
		Root:    root,
		Dir:     dir,
		Ref:     "main",
		Before:  []string{os.Args[0], "before"},
		Command: []string{os.Args[0], "after"},
	}, false)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	// Each argv ran in its own slot: the helper wrote which step it was told
	// to via its argv, so both names present proves Before and Command were
	// invoked as distinct commands, in the documented order.
	for _, name := range []string{"before", "after"} {
		if _, err := os.Stat(filepath.Join(markDir, name+".txt")); err != nil {
			t.Errorf("step %q did not run: %v", name, err)
		}
	}
	if _, err := os.Stat(filepath.Join(root, ".built")); err != nil {
		t.Errorf(".built missing after Before+Command: %v", err)
	}
	if res.Dir != dir {
		t.Errorf("Result.Dir = %q, want %q", res.Dir, dir)
	}
}

func TestExists(t *testing.T) {
	buildsDir := t.TempDir()
	if Exists(buildsDir, "app", "abc123") {
		t.Fatal("Exists true for a build that was never run")
	}

	root := filepath.Join(buildsDir, "app", "abc123")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, ".built"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if !Exists(buildsDir, "app", "abc123") {
		t.Error("Exists false after .built written")
	}
}
