package git

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// gitPath verifies git is available; every test shells out to real git.
func gitPath(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not on PATH")
	}
	if _, err := exec.LookPath("tar"); err != nil {
		t.Skip("tar not on PATH")
	}
}

// runGitIn runs git in dir and returns trimmed combined output, failing the
// test on error.
func runGitIn(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return strings.TrimSpace(string(out))
}

// newSourceRepo creates a source repository with one committed file, so the
// mirror has something to fetch.
func newSourceRepo(t *testing.T, dir string) string {
	t.Helper()
	repo := filepath.Join(dir, "src")
	if err := os.MkdirAll(repo, 0o755); err != nil {
		t.Fatal(err)
	}
	runGitIn(t, repo, "init", "-q")
	runGitIn(t, repo, "config", "user.email", "test@example.com")
	runGitIn(t, repo, "config", "user.name", "test")
	writeFile(t, repo, "hello.txt", "hello\n")
	runGitIn(t, repo, "add", "hello.txt")
	runGitIn(t, repo, "commit", "-q", "-m", "one")
	return repo
}

// commit adds or updates file with content and returns the commit id.
func commit(t *testing.T, repo, file, content, msg string) string {
	t.Helper()
	writeFile(t, repo, file, content)
	runGitIn(t, repo, "add", file)
	runGitIn(t, repo, "commit", "-q", "-m", msg)
	return runGitIn(t, repo, "rev-parse", "HEAD")
}

// writeFile writes content to a file under dir, creating parent directories.
func writeFile(t *testing.T, dir, name, content string) {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// mirrorRef returns the object id of a ref in the mirror, for asserting what
// was fetched.
func mirrorRef(t *testing.T, mirrorDir, ref string) string {
	t.Helper()
	out := runGitIn(t, "", "--git-dir="+mirrorDir, "rev-parse", ref)
	return out
}

func TestEnsureMirrorCreatesAndRefetches(t *testing.T) {
	gitPath(t)
	ctx := context.Background()

	forms := []struct {
		name string
		url  func(repo string) string
	}{
		{"local path", func(repo string) string { return repo }},
		{"file url", func(repo string) string { return "file://" + repo }},
	}

	for _, form := range forms {
		t.Run(form.name, func(t *testing.T) {
			stateDir := t.TempDir()
			repo := newSourceRepo(t, t.TempDir())
			url := form.url(repo)
			first := runGitIn(t, repo, "rev-parse", "HEAD")
			runGitIn(t, repo, "branch", "feature/x")
			runGitIn(t, repo, "tag", "v1.0.0")

			m, err := EnsureMirror(ctx, stateDir, "app", url)
			if err != nil {
				t.Fatalf("EnsureMirror: %v", err)
			}
			wantDir := filepath.Join(stateDir, "mirrors", "app.git")
			if m.Dir != wantDir {
				t.Fatalf("Mirror.Dir = %q, want %q", m.Dir, wantDir)
			}
			if m.URL != url {
				t.Fatalf("Mirror.URL = %q, want %q", m.URL, url)
			}
			if got := mirrorRef(t, m.Dir, "refs/heads/master"); got != first {
				t.Errorf("master after first fetch = %s, want %s", got, first)
			}
			if got := mirrorRef(t, m.Dir, "refs/heads/feature/x"); got != first {
				t.Errorf("feature/x after first fetch = %s, want %s", got, first)
			}
			if got := mirrorRef(t, m.Dir, "refs/tags/v1.0.0"); got != first {
				t.Errorf("v1.0.0 after first fetch = %s, want %s", got, first)
			}

			// A second EnsureMirror must fetch the new commit without
			// recreating the mirror.
			second := commit(t, repo, "hello.txt", "hello again\n", "two")
			if _, err := EnsureMirror(ctx, stateDir, "app", url); err != nil {
				t.Fatalf("EnsureMirror (refetch): %v", err)
			}
			if got := mirrorRef(t, m.Dir, "refs/heads/master"); got != second {
				t.Errorf("master after refetch = %s, want %s", got, second)
			}
		})
	}
}

func TestResolve(t *testing.T) {
	gitPath(t)
	ctx := context.Background()

	stateDir := t.TempDir()
	repo := newSourceRepo(t, t.TempDir())
	first := runGitIn(t, repo, "rev-parse", "HEAD")
	runGitIn(t, repo, "branch", "feature/x")
	runGitIn(t, repo, "tag", "v1.0.0")
	second := commit(t, repo, "hello.txt", "two\n", "two")

	m, err := EnsureMirror(ctx, stateDir, "app", repo)
	if err != nil {
		t.Fatalf("EnsureMirror: %v", err)
	}

	cases := []struct {
		ref  string
		want string
	}{
		{"master", second},
		{"feature/x", first},
		{"v1.0.0", first},
		{"refs/heads/feature/x", first},
		{"refs/heads/master", second},
	}
	for _, tc := range cases {
		got, err := m.Resolve(ctx, tc.ref)
		if err != nil {
			t.Errorf("Resolve(%q): %v", tc.ref, err)
			continue
		}
		if got != tc.want {
			t.Errorf("Resolve(%q) = %s, want %s", tc.ref, got, tc.want)
		}
	}

	if _, err := m.Resolve(ctx, "does-not-exist"); !errors.Is(err, ErrNoRef) {
		t.Errorf("Resolve(does-not-exist) error = %v, want ErrNoRef", err)
	}
}

func TestRemoteHeads(t *testing.T) {
	gitPath(t)
	ctx := context.Background()

	stateDir := t.TempDir()
	repo := newSourceRepo(t, t.TempDir())
	runGitIn(t, repo, "branch", "feature/x")
	runGitIn(t, repo, "branch", "another")
	runGitIn(t, repo, "tag", "v1.0.0")

	m, err := EnsureMirror(ctx, stateDir, "app", repo)
	if err != nil {
		t.Fatalf("EnsureMirror: %v", err)
	}

	got, err := m.RemoteHeads(ctx)
	if err != nil {
		t.Fatalf("RemoteHeads: %v", err)
	}
	want := []string{"another", "feature/x", "master"}
	if len(got) != len(want) {
		t.Fatalf("RemoteHeads = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("RemoteHeads = %v, want %v", got, want)
		}
		if strings.HasPrefix(got[i], "refs/") {
			t.Errorf("RemoteHeads[%d] = %q, must not have refs/ prefix", i, got[i])
		}
	}
}

func TestDefaultBranch(t *testing.T) {
	gitPath(t)
	ctx := context.Background()

	stateDir := t.TempDir()
	repo := newSourceRepo(t, t.TempDir())
	runGitIn(t, repo, "branch", "feature/x")

	m, err := EnsureMirror(ctx, stateDir, "app", repo)
	if err != nil {
		t.Fatalf("EnsureMirror: %v", err)
	}

	got, err := m.DefaultBranch(ctx)
	if err != nil {
		t.Fatalf("DefaultBranch: %v", err)
	}
	// The source repo's own HEAD names the branch; a bare mirror does not set
	// refs/remotes/origin/HEAD, so ls-remote --symref is the only source.
	want := runGitIn(t, repo, "symbolic-ref", "--short", "HEAD")
	if got != want {
		t.Fatalf("DefaultBranch() = %q, want %q", got, want)
	}
	if strings.HasPrefix(got, "refs/") {
		t.Fatalf("DefaultBranch() = %q, want the name without a refs/ prefix", got)
	}
	if got == "feature/x" {
		t.Fatalf("DefaultBranch() = %q, want HEAD's target, not another branch", got)
	}
}

func TestDefaultBranchWithoutHEAD(t *testing.T) {
	gitPath(t)
	ctx := context.Background()

	stateDir := t.TempDir()
	bare := filepath.Join(t.TempDir(), "bare.git")
	runGitIn(t, "", "init", "--bare", "-q", bare)

	m, err := EnsureMirror(ctx, stateDir, "app", bare)
	if err != nil {
		t.Fatalf("EnsureMirror: %v", err)
	}
	if _, err := m.DefaultBranch(ctx); !errors.Is(err, ErrNoRef) {
		t.Fatalf("DefaultBranch on a remote with no HEAD branch = %v, want ErrNoRef", err)
	}
}

func TestCheckout(t *testing.T) {
	gitPath(t)
	ctx := context.Background()

	stateDir := t.TempDir()
	repo := newSourceRepo(t, t.TempDir())
	sha := commit(t, repo, "sub/nested.txt", "nested\n", "two")

	m, err := EnsureMirror(ctx, stateDir, "app", repo)
	if err != nil {
		t.Fatalf("EnsureMirror: %v", err)
	}

	dest := filepath.Join(t.TempDir(), "out")
	if err := m.Checkout(ctx, sha, dest); err != nil {
		t.Fatalf("Checkout: %v", err)
	}

	// Files land in dest, no .git directory is created.
	got, err := os.ReadFile(filepath.Join(dest, "hello.txt"))
	if err != nil {
		t.Fatalf("read hello.txt: %v", err)
	}
	if string(got) != "hello\n" {
		t.Errorf("hello.txt = %q, want %q", got, "hello\n")
	}
	if got, err := os.ReadFile(filepath.Join(dest, "sub", "nested.txt")); err != nil || string(got) != "nested\n" {
		t.Errorf("sub/nested.txt = %q, %v; want %q", got, err, "nested\n")
	}
	if _, err := os.Stat(filepath.Join(dest, ".git")); !os.IsNotExist(err) {
		t.Errorf(".git exists in checkout (stat err = %v), want absent", err)
	}
}

func TestCheckoutRefusesNonEmptyDest(t *testing.T) {
	gitPath(t)
	ctx := context.Background()

	stateDir := t.TempDir()
	repo := newSourceRepo(t, t.TempDir())
	sha := runGitIn(t, repo, "rev-parse", "HEAD")

	m, err := EnsureMirror(ctx, stateDir, "app", repo)
	if err != nil {
		t.Fatalf("EnsureMirror: %v", err)
	}

	dest := t.TempDir()
	writeFile(t, dest, "occupied.txt", "do not clobber\n")

	err = m.Checkout(ctx, sha, dest)
	if err == nil {
		t.Fatal("Checkout into non-empty dest succeeded, want refusal")
	}
	if !strings.Contains(err.Error(), "not empty") {
		t.Errorf("Checkout error = %v, want mention of non-empty dest", err)
	}
	// The existing file must be untouched and nothing exported.
	if got, readErr := os.ReadFile(filepath.Join(dest, "occupied.txt")); readErr != nil || string(got) != "do not clobber\n" {
		t.Errorf("occupied.txt changed: %q, %v", got, readErr)
	}
	if _, statErr := os.Stat(filepath.Join(dest, "hello.txt")); !os.IsNotExist(statErr) {
		t.Errorf("hello.txt exported despite refusal (stat err = %v)", statErr)
	}
}

// TestCheckoutFetchesMissingCommit exercises the fetch-before-archive path:
// Resolve sees a commit the mirror has not yet fetched, and Checkout must pull
// it into the mirror itself.
func TestCheckoutFetchesMissingCommit(t *testing.T) {
	gitPath(t)
	ctx := context.Background()

	stateDir := t.TempDir()
	repo := newSourceRepo(t, t.TempDir())
	m, err := EnsureMirror(ctx, stateDir, "app", repo)
	if err != nil {
		t.Fatalf("EnsureMirror: %v", err)
	}
	if got := mirrorRef(t, m.Dir, "refs/heads/master"); got == "" {
		t.Fatal("mirror has no master after EnsureMirror")
	}

	// Advance the remote without re-fetching the mirror.
	sha := commit(t, repo, "late.txt", "late content\n", "late")
	resolved, err := m.Resolve(ctx, "master")
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if resolved != sha {
		t.Fatalf("Resolve = %s, want %s", resolved, sha)
	}

	dest := filepath.Join(t.TempDir(), "out")
	if err := m.Checkout(ctx, sha, dest); err != nil {
		t.Fatalf("Checkout: %v", err)
	}
	if got, err := os.ReadFile(filepath.Join(dest, "late.txt")); err != nil || string(got) != "late content\n" {
		t.Errorf("late.txt = %q, %v; want %q", got, err, "late content\n")
	}
}
