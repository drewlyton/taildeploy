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

// newSourceRepo creates a source repository with one committed file.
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

func TestResolve(t *testing.T) {
	gitPath(t)
	ctx := context.Background()

	repo := newSourceRepo(t, t.TempDir())
	first := runGitIn(t, repo, "rev-parse", "HEAD")
	runGitIn(t, repo, "branch", "feature/x")
	runGitIn(t, repo, "tag", "v1.0.0")
	second := commit(t, repo, "hello.txt", "two\n", "two")

	m := Remote{URL: repo}

	cases := []struct {
		ref     string
		wantSHA string
		wantRef string
	}{
		{"master", second, "refs/heads/master"},
		{"feature/x", first, "refs/heads/feature/x"},
		{"v1.0.0", first, "refs/tags/v1.0.0"},
		{"refs/heads/feature/x", first, "refs/heads/feature/x"},
		{"refs/heads/master", second, "refs/heads/master"},
	}
	for _, tc := range cases {
		got, err := m.Resolve(ctx, tc.ref)
		if err != nil {
			t.Errorf("Resolve(%q): %v", tc.ref, err)
			continue
		}
		if got.SHA != tc.wantSHA {
			t.Errorf("Resolve(%q).SHA = %s, want %s", tc.ref, got.SHA, tc.wantSHA)
		}
		if got.Ref != tc.wantRef {
			t.Errorf("Resolve(%q).Ref = %s, want %s", tc.ref, got.Ref, tc.wantRef)
		}
	}

	if _, err := m.Resolve(ctx, "does-not-exist"); !errors.Is(err, ErrNoRef) {
		t.Errorf("Resolve(does-not-exist) error = %v, want ErrNoRef", err)
	}
}

func TestRemoteHeads(t *testing.T) {
	gitPath(t)
	ctx := context.Background()

	repo := newSourceRepo(t, t.TempDir())
	runGitIn(t, repo, "branch", "feature/x")
	runGitIn(t, repo, "branch", "another")
	runGitIn(t, repo, "tag", "v1.0.0")

	m := Remote{URL: repo}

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

	repo := newSourceRepo(t, t.TempDir())
	runGitIn(t, repo, "branch", "feature/x")

	m := Remote{URL: repo}

	got, err := m.DefaultBranch(ctx)
	if err != nil {
		t.Fatalf("DefaultBranch: %v", err)
	}
	// ls-remote --symref is the only source: there is no local clone that
	// could carry refs/remotes/origin/HEAD.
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

	bare := filepath.Join(t.TempDir(), "bare.git")
	runGitIn(t, "", "init", "--bare", "-q", bare)

	m := Remote{URL: bare}
	if _, err := m.DefaultBranch(ctx); !errors.Is(err, ErrNoRef) {
		t.Fatalf("DefaultBranch on a remote with no HEAD branch = %v, want ErrNoRef", err)
	}
}

func TestMaterialize(t *testing.T) {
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
			repo := newSourceRepo(t, t.TempDir())
			url := form.url(repo)
			sha := commit(t, repo, "sub/nested.txt", "nested\n", "two")

			resolved, err := (Remote{URL: url}).Resolve(ctx, "master")
			if err != nil {
				t.Fatalf("Resolve: %v", err)
			}

			dest := filepath.Join(t.TempDir(), "out")
			got, err := Materialize(ctx, url, resolved.Ref, dest)
			if err != nil {
				t.Fatalf("Materialize: %v", err)
			}
			if got != sha {
				t.Errorf("Materialize sha = %s, want %s", got, sha)
			}

			// The work tree carries the files, and the .git directory is left
			// in place on purpose (git rev-parse --show-toplevel must work).
			if file, err := os.ReadFile(filepath.Join(dest, "hello.txt")); err != nil || string(file) != "hello\n" {
				t.Errorf("hello.txt = %q, %v; want %q", file, err, "hello\n")
			}
			if file, err := os.ReadFile(filepath.Join(dest, "sub", "nested.txt")); err != nil || string(file) != "nested\n" {
				t.Errorf("sub/nested.txt = %q, %v; want %q", file, err, "nested\n")
			}
			if _, err := os.Stat(filepath.Join(dest, ".git")); err != nil {
				t.Errorf(".git missing from work tree: %v", err)
			}
			if top := runGitIn(t, dest, "rev-parse", "--show-toplevel"); top != resolvedTop(t, dest) {
				t.Errorf("rev-parse --show-toplevel = %q, want %q", top, resolvedTop(t, dest))
			}
		})
	}
}

// resolvedTop returns the real path of dest, which is what
// `git rev-parse --show-toplevel` reports on a system with symlinked /tmp.
func resolvedTop(t *testing.T, dest string) string {
	t.Helper()
	real, err := filepath.EvalSymlinks(dest)
	if err != nil {
		return dest
	}
	return real
}

func TestMaterializeRefusesNonEmptyDest(t *testing.T) {
	gitPath(t)
	ctx := context.Background()

	repo := newSourceRepo(t, t.TempDir())
	sha := runGitIn(t, repo, "rev-parse", "HEAD")

	dest := t.TempDir()
	writeFile(t, dest, "occupied.txt", "do not clobber\n")

	_, err := Materialize(ctx, repo, "refs/heads/master", dest)
	if err == nil {
		t.Fatal("Materialize into non-empty dest succeeded, want refusal")
	}
	if !strings.Contains(err.Error(), "not empty") {
		t.Errorf("Materialize error = %v, want mention of non-empty dest", err)
	}
	// The existing file must be untouched and nothing fetched.
	if got, readErr := os.ReadFile(filepath.Join(dest, "occupied.txt")); readErr != nil || string(got) != "do not clobber\n" {
		t.Errorf("occupied.txt changed: %q, %v", got, readErr)
	}
	if _, statErr := os.Stat(filepath.Join(dest, "hello.txt")); !os.IsNotExist(statErr) {
		t.Errorf("hello.txt materialized despite refusal (stat err = %v)", statErr)
	}
	_ = sha
}

// TestMaterializeBuildsWhatTheFetchReturned exercises the moving-ref case: the
// sha Resolve predicted is not what Materialize ends up checking out, and the
// returned sha is the one that is really on disk.
func TestMaterializeBuildsWhatTheFetchReturned(t *testing.T) {
	gitPath(t)
	ctx := context.Background()

	repo := newSourceRepo(t, t.TempDir())
	predicted := runGitIn(t, repo, "rev-parse", "HEAD")

	// The ref moves after Resolve but before the fetch.
	moved := commit(t, repo, "late.txt", "late content\n", "late")

	dest := filepath.Join(t.TempDir(), "out")
	got, err := Materialize(ctx, repo, "refs/heads/master", dest)
	if err != nil {
		t.Fatalf("Materialize: %v", err)
	}
	if got != moved {
		t.Fatalf("Materialize sha = %s, want the fetched commit %s", got, moved)
	}
	if got == predicted {
		t.Fatal("test did not actually move the ref")
	}
	if file, err := os.ReadFile(filepath.Join(dest, "late.txt")); err != nil || string(file) != "late content\n" {
		t.Errorf("late.txt = %q, %v; want %q", file, err, "late content\n")
	}
}
