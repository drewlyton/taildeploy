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
		// Record a named step in the MARK directory.
		if step != "" && os.Getenv("MARK") != "" {
			_ = os.WriteFile(filepath.Join(os.Getenv("MARK"), step+".txt"), []byte("ran\n"), 0o644)
		}
		fmt.Println("build finished")
		os.Exit(0)
	case "env":
		// Record the temp dirs the build was handed so the test can prove they
		// point inside the release root.
		if m := os.Getenv("MARK"); m != "" {
			body := os.Getenv("TMPDIR") + "\n" + os.Getenv("GOTMPDIR") + "\n"
			_ = os.WriteFile(m, []byte(body), 0o644)
		}
		os.Exit(0)
	case "mode":
		// Record the mode of the scratch dir the build was handed.
		if m := os.Getenv("MARK"); m != "" {
			info, err := os.Stat(os.Getenv("TMPDIR"))
			if err != nil {
				fmt.Println(err)
				os.Exit(1)
			}
			_ = os.WriteFile(m, []byte(fmt.Sprintf("%04o\n", info.Mode().Perm())), 0o644)
		}
		os.Exit(0)
	case "goflags":
		// Record the GOFLAGS the build was handed.
		if m := os.Getenv("MARK"); m != "" {
			_ = os.WriteFile(m, []byte(os.Getenv("GOFLAGS")+"\n"), 0o644)
		}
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
func newRoot(t *testing.T, project, commit string) (buildsDir, root, dir string) {
	t.Helper()
	buildsDir = t.TempDir()
	root = filepath.Join(buildsDir, project, commit)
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
	if meta.Project != "app" || meta.Ref != "main" || meta.Commit != "abc123" {
		t.Errorf("Meta = %+v, want project=app ref=main commit=abc123", meta)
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
}

// TestRunKeepsScratchInsideRelease pins the containment fix: a build's TMPDIR
// and GOTMPDIR are the release's own .tmp directory, and Run removes it before
// it returns, so a killed build's leftovers are inside the release and are
// reclaimed with it rather than accumulating in the system temp directory.
func TestRunKeepsScratchInsideRelease(t *testing.T) {
	setHelper(t, "env")
	mark := filepath.Join(t.TempDir(), "env")
	t.Setenv("MARK", mark)

	ctx := context.Background()
	buildsDir, root, dir := newRoot(t, "app", "abc123")

	if _, err := Run(ctx, buildsDir, "app", "abc123", Spec{Root: root, Dir: dir, Ref: "main", Command: []string{os.Args[0]}}, false); err != nil {
		t.Fatalf("Run: %v", err)
	}

	got, err := os.ReadFile(mark)
	if err != nil {
		t.Fatalf("read env mark: %v", err)
	}
	lines := strings.Split(strings.TrimRight(string(got), "\n"), "\n")
	want := filepath.Join(root, ScratchDirName)
	for i, name := range []string{"TMPDIR", "GOTMPDIR"} {
		if lines[i] != want {
			t.Errorf("%s = %q, want %q", name, lines[i], want)
		}
	}
	if _, err := os.Stat(want); !os.IsNotExist(err) {
		t.Errorf("scratch %s survived Run (stat err = %v)", want, err)
	}
}

// TestRunNarrowsTheReleaseRoot pins the mode a build's toolchain inherits. The
// release root is forced to 0755 even when it already exists wider — a release
// root made by `git clone` under the systemd user manager's umask 0002 is 0775
// — and the scratch dir inside it is 0700. The scratch dir is what the build is
// handed as TMPDIR, and a tool that materializes a cache there (an
// napi-rs-backed native binding, for one) refuses a path another account can
// write: the failure is a build step exiting 1 with nothing in its output about
// permissions. The walk a toolchain makes covers every ancestor, not just the
// parent, so a directory above the release root is closed too — those belong to
// the operator, whose umask 002 is what made them 0775.
func TestRunNarrowsTheReleaseRoot(t *testing.T) {
	setHelper(t, "mode")
	mark := filepath.Join(t.TempDir(), "mode")
	t.Setenv("MARK", mark)

	ctx := context.Background()
	buildsDir, root, dir := newRoot(t, "app", "abc123")
	// The release root `git clone` would have made, and the builds dir above it
	// the operator made with their own umask.
	for _, d := range []string{root, buildsDir} {
		if err := os.Chmod(d, 0o775); err != nil {
			t.Fatal(err)
		}
	}

	if _, err := Run(ctx, buildsDir, "app", "abc123", Spec{Root: root, Dir: dir, Ref: "main", Command: []string{os.Args[0]}}, false); err != nil {
		t.Fatalf("Run: %v", err)
	}

	info, err := os.Stat(root)
	if err != nil {
		t.Fatal(err)
	}
	if got := info.Mode().Perm(); got != 0o755 {
		t.Errorf("release root mode = %04o, want 0755", got)
	}
	info, err = os.Stat(buildsDir)
	if err != nil {
		t.Fatal(err)
	}
	if got := info.Mode().Perm(); got != 0o755 {
		t.Errorf("builds dir mode above the release root = %04o, want 0755", got)
	}
	if got := strings.TrimSpace(readText(t, mark)); got != "0700" {
		t.Errorf("scratch mode during the build = %q, want 0700", got)
	}
}

func readText(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// TestGoFlags pins the GOFLAGS value a build is handed: -trimpath, on top of
// whatever the daemon inherited and never duplicated.
func TestGoFlags(t *testing.T) {
	for _, tc := range []struct {
		in, want string
	}{
		{"", "-trimpath"},
		{"   ", "-trimpath"},
		{"-trimpath", "-trimpath"},
		{"--trimpath", "--trimpath"},
		{"-mod=mod", "-mod=mod -trimpath"},
		{"-mod=mod -trimpath", "-mod=mod -trimpath"},
		{"-ldflags=-s -trimpath -mod=vendor", "-ldflags=-s -trimpath -mod=vendor"},
	} {
		if got := goFlags(tc.in); got != tc.want {
			t.Errorf("goFlags(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

// TestRunTrimsPathsFromTheBuild pins the default: a build runs with -trimpath,
// so the object it produces does not depend on the commit's checkout path and
// the shared cache can be reused across commits rather than re-stored whole for
// each one.
func TestRunTrimsPathsFromTheBuild(t *testing.T) {
	setHelper(t, "goflags")
	mark := filepath.Join(t.TempDir(), "goflags")
	t.Setenv("MARK", mark)

	ctx := context.Background()
	buildsDir, root, dir := newRoot(t, "app", "abc123")
	if _, err := Run(ctx, buildsDir, "app", "abc123", Spec{Root: root, Dir: dir, Ref: "main", Command: []string{os.Args[0]}}, false); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if got := strings.TrimSpace(readText(t, mark)); got != "-trimpath" {
		t.Errorf("GOFLAGS in the build = %q, want %q", got, "-trimpath")
	}
}

// TestRunKeepsInheritedGoFlags pins that the daemon's own GOFLAGS is kept, with
// -trimpath added to it rather than replacing it.
func TestRunKeepsInheritedGoFlags(t *testing.T) {
	setHelper(t, "goflags")
	mark := filepath.Join(t.TempDir(), "goflags")
	t.Setenv("MARK", mark)
	t.Setenv("GOFLAGS", "-mod=mod")

	ctx := context.Background()
	buildsDir, root, dir := newRoot(t, "app", "abc123")
	if _, err := Run(ctx, buildsDir, "app", "abc123", Spec{Root: root, Dir: dir, Ref: "main", Command: []string{os.Args[0]}}, false); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if got := strings.TrimSpace(readText(t, mark)); got != "-mod=mod -trimpath" {
		t.Errorf("GOFLAGS in the build = %q, want %q", got, "-mod=mod -trimpath")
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
	stale, err := json.Marshal(Meta{Project: "app", Ref: "main", Commit: "abc123"})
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

func TestMetaFor(t *testing.T) {
	setHelper(t, "ok")
	ctx := context.Background()
	buildsDir, root, dir := newRoot(t, "app", "abc123")
	spec := Spec{Root: root, Dir: dir, Ref: "main", Command: []string{os.Args[0]}}

	if _, ok := MetaFor(buildsDir, "app", "abc123"); ok {
		t.Fatal("MetaFor reported a meta for a build that was never run")
	}

	res, err := Run(ctx, buildsDir, "app", "abc123", spec, false)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	meta, ok := MetaFor(buildsDir, "app", "abc123")
	if !ok {
		t.Fatal("MetaFor reported no meta for a completed build")
	}
	if !meta.FinishedAt.Equal(res.Meta.FinishedAt) {
		t.Errorf("MetaFor FinishedAt = %v, want %v", meta.FinishedAt, res.Meta.FinishedAt)
	}
	if _, ok := MetaFor(buildsDir, "app", "other"); ok {
		t.Error("MetaFor reported a meta for a commit that was never built")
	}
}

func TestList(t *testing.T) {
	buildsDir := t.TempDir()
	writeRelease := func(project, commit string, built bool) {
		root := filepath.Join(buildsDir, project, commit)
		if err := os.MkdirAll(root, 0o755); err != nil {
			t.Fatal(err)
		}
		if built {
			if err := os.WriteFile(filepath.Join(root, ".built"), nil, 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}
	writeRelease("app", "abc", true)
	writeRelease("app", "def", false)
	writeRelease("other", "ghi", true)
	// A stray file at the project level is not a release.
	if err := os.WriteFile(filepath.Join(buildsDir, "stray"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}

	got, err := List(buildsDir)
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	type entry struct {
		project, commit string
		built           bool
	}
	have := make([]entry, 0, len(got))
	for _, r := range got {
		have = append(have, entry{r.Project, r.Commit, r.Built})
	}
	want := []entry{{"app", "abc", true}, {"app", "def", false}, {"other", "ghi", true}}
	if len(have) != len(want) {
		t.Fatalf("List = %v, want %v", have, want)
	}
	for i := range want {
		if have[i] != want[i] {
			t.Errorf("List[%d] = %v, want %v", i, have[i], want[i])
		}
	}

	if got, err := List(filepath.Join(buildsDir, "missing")); err != nil || got != nil {
		t.Errorf("List(missing) = %v, %v; want nil, nil", got, err)
	}
}
