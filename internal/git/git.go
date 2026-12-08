// Package git maintains bare mirrors of remote repositories and exports
// specific commits from them.
//
// The daemon needs two things that can only be obtained by shelling out to
// git: the commit a ref points to right now (resolve), and the files at a
// commit (checkout). Both go through a local bare mirror so that a build
// never races a moving remote ref: the mirror is fetched first, and the
// checkout exports exactly the commit the fetch saw.
//
// This package deliberately has no in-process git implementation and no test
// fake. Tests use real temporary repositories, because git's behaviour is the
// thing under test. Local paths and file:// URLs are both accepted wherever
// a repository location appears.
package git

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// ErrNoRef is returned by Resolve when no candidate ref exists on the remote.
var ErrNoRef = errors.New("git: ref not found")

// Mirror is a bare copy of a remote repository, kept at Dir.
type Mirror struct {
	Dir string
	URL string
}

// EnsureMirror returns the mirror for name, creating or updating the bare
// repository at <stateDir>/mirrors/<name>.git with refs/heads/* and
// refs/tags/* of url.
//
// The first call creates the repository and its origin remote; later calls
// only fetch, so an existing mirror is brought up to date in place. The fetch
// refspecs are passed explicitly so the mirror never depends on the remote's
// default fetch configuration or on any configured refspec surviving a
// partially-interrupted first attempt.
func EnsureMirror(ctx context.Context, stateDir, name, url string) (Mirror, error) {
	m := Mirror{
		Dir: filepath.Join(stateDir, "mirrors", name+".git"),
		URL: url,
	}
	if err := os.MkdirAll(filepath.Dir(m.Dir), 0o755); err != nil {
		return Mirror{}, fmt.Errorf("git: create mirror dir: %w", err)
	}

	if _, err := os.Stat(m.Dir); errors.Is(err, os.ErrNotExist) {
		if err := runGit(ctx, "", nil, "init", "--bare", m.Dir); err != nil {
			return Mirror{}, fmt.Errorf("git: init mirror: %w", err)
		}
		if err := runGit(ctx, "", nil, "--git-dir="+m.Dir, "remote", "add", "origin", url); err != nil {
			return Mirror{}, fmt.Errorf("git: add origin remote: %w", err)
		}
		if err := runGit(ctx, "", nil, "--git-dir="+m.Dir, "config", "--add", "remote.origin.fetch", "+refs/heads/*:refs/heads/*"); err != nil {
			return Mirror{}, fmt.Errorf("git: set heads refspec: %w", err)
		}
		if err := runGit(ctx, "", nil, "--git-dir="+m.Dir, "config", "--add", "remote.origin.fetch", "+refs/tags/*:refs/tags/*"); err != nil {
			return Mirror{}, fmt.Errorf("git: set tags refspec: %w", err)
		}
	} else if err != nil {
		return Mirror{}, fmt.Errorf("git: stat mirror: %w", err)
	}

	if err := m.fetch(ctx); err != nil {
		return Mirror{}, fmt.Errorf("git: fetch %s: %w", url, err)
	}
	return m, nil
}

// fetch updates the mirror's heads and tags from origin, pruning refs the
// remote no longer has.
func (m Mirror) fetch(ctx context.Context) error {
	return runGit(ctx, "", nil,
		"--git-dir="+m.Dir, "fetch", "--prune", "origin",
		"+refs/heads/*:refs/heads/*", "+refs/tags/*:refs/tags/*")
}

// Resolve returns the object id the remote currently has for ref.
//
// It asks the remote (not the mirror) so the answer is always current. A bare
// name is matched as refs/heads/<ref> and then refs/tags/<ref>, so both "main"
// and "refs/heads/main" resolve and a branch wins over a same-named tag; a
// fully qualified refs/... is matched verbatim. The returned ref names are
// compared exactly, so a glob metacharacter in the ref cannot match something
// else. If none exist, Resolve returns ErrNoRef.
func (m Mirror) Resolve(ctx context.Context, ref string) (string, error) {
	candidates := []string{ref}
	if !strings.HasPrefix(ref, "refs/") {
		candidates = []string{"refs/heads/" + ref, "refs/tags/" + ref}
	}

	var lines []string
	for _, c := range candidates {
		l, err := m.lsRemote(ctx, c)
		if err != nil {
			return "", err
		}
		lines = append(lines, l...)
	}
	// Preference order is head then tag, applied by exact match here rather
	// than relying on ls-remote's sort order.
	for _, c := range candidates {
		if sha := shaForRef(lines, c); sha != "" {
			return sha, nil
		}
	}
	return "", ErrNoRef
}

// RemoteHeads lists the remote's branch names, without the refs/heads/
// prefix.
func (m Mirror) RemoteHeads(ctx context.Context) ([]string, error) {
	var buf bytes.Buffer
	if err := runGit(ctx, "", &buf, "ls-remote", "--heads", m.URL); err != nil {
		return nil, fmt.Errorf("git: ls-remote heads %s: %w", m.URL, err)
	}

	var heads []string
	sc := bufio.NewScanner(&buf)
	for sc.Scan() {
		fields := strings.Fields(sc.Text())
		if len(fields) < 2 {
			continue
		}
		heads = append(heads, strings.TrimPrefix(fields[1], "refs/heads/"))
	}
	if err := sc.Err(); err != nil {
		return nil, fmt.Errorf("git: read ls-remote output: %w", err)
	}
	return heads, nil
}

// DefaultBranch returns the remote's default branch name, without the
// refs/heads/ prefix. It asks the remote with `ls-remote --symref <url> HEAD`,
// which is the only way to learn HEAD's target without a full clone; a bare
// mirror made by EnsureMirror does not set refs/remotes/origin/HEAD.
//
// It returns ErrNoRef for a remote with no HEAD (for example an empty
// repository), because such a remote has no branch a deployment could track.
func (m Mirror) DefaultBranch(ctx context.Context) (string, error) {
	var buf bytes.Buffer
	if err := runGit(ctx, "", &buf, "ls-remote", "--symref", m.URL, "HEAD"); err != nil {
		return "", fmt.Errorf("git: ls-remote --symref %s HEAD: %w", m.URL, err)
	}

	sc := bufio.NewScanner(&buf)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		rest, ok := strings.CutPrefix(line, "ref: ")
		if !ok {
			continue
		}
		// "ref: refs/heads/main\tHEAD"
		fields := strings.Fields(rest)
		if len(fields) == 0 {
			continue
		}
		branch := strings.TrimPrefix(fields[0], "refs/heads/")
		if branch == "" || branch == fields[0] {
			// A symref that is not a branch (for example refs/tags/...): no
			// deployable default branch.
			continue
		}
		return branch, nil
	}
	if err := sc.Err(); err != nil {
		return "", fmt.Errorf("git: read ls-remote --symref output: %w", err)
	}
	return "", fmt.Errorf("git: remote %s has no HEAD branch: %w", m.URL, ErrNoRef)
}

// Checkout exports the commit at sha into dest, without a .git directory.
//
// dest must be absent or empty; anything else is refused so that a checkout
// can never overwrite a previous release in place. If the commit is not yet
// in the mirror it is fetched first, then the commit is archived from the
// mirror and extracted into dest.
func (m Mirror) Checkout(ctx context.Context, sha, dest string) error {
	entries, err := os.ReadDir(dest)
	switch {
	case err == nil && len(entries) > 0:
		return fmt.Errorf("git: checkout destination %s is not empty", dest)
	case err != nil && !errors.Is(err, os.ErrNotExist):
		return fmt.Errorf("git: inspect checkout destination %s: %w", dest, err)
	}

	// The mirror owns the object store; make sure the commit is present
	// before archiving from it. The ^{commit} suffix also peels an annotated
	// tag to its commit, which is what EnsureMirror may have stored if the
	// ref was a tag.
	if err := runGit(ctx, "", nil, "--git-dir="+m.Dir, "cat-file", "-e", sha+"^{commit}"); err != nil {
		if err := runGit(ctx, "", nil, "--git-dir="+m.Dir, "fetch", "origin", sha); err != nil {
			return fmt.Errorf("git: fetch commit %s: %w", sha, err)
		}
	}

	if err := os.MkdirAll(dest, 0o755); err != nil {
		return fmt.Errorf("git: create checkout destination: %w", err)
	}
	return m.archive(ctx, sha, dest)
}

// archive streams `git archive` from the mirror into `tar -x` in dest. The
// archive is created straight from the bare repository, so no work tree or
// .git directory ever exists in dest.
func (m Mirror) archive(ctx context.Context, sha, dest string) error {
	archive := exec.CommandContext(ctx, "git", "--git-dir="+m.Dir, "archive", sha)
	extract := exec.CommandContext(ctx, "tar", "-x", "-C", dest)

	pr, pw := io.Pipe()
	archive.Stdout = pw
	extract.Stdin = pr

	var archiveErr, extractErr bytes.Buffer
	archive.Stderr = &archiveErr
	extract.Stderr = &extractErr

	done := make(chan error, 1)
	go func() {
		done <- archive.Run()
		pw.Close()
	}()

	if err := extract.Run(); err != nil {
		pr.Close() // unblock archive if extract exited before consuming all input
		arcErr := <-done
		msg := fmt.Sprintf("git: extract checkout: %v: %s", err, strings.TrimSpace(extractErr.String()))
		if arcErr != nil {
			// tar commonly fails with a bare "unexpected EOF"; the archive
			// error is the one that names the real cause.
			msg += fmt.Sprintf(" (archive: %v: %s)", arcErr, strings.TrimSpace(archiveErr.String()))
		}
		return errors.New(msg)
	}
	if err := <-done; err != nil {
		return fmt.Errorf("git: archive %s: %w: %s", sha, err, strings.TrimSpace(archiveErr.String()))
	}
	return nil
}

// lsRemote runs `git ls-remote <url> <pattern>` and returns the non-empty
// output lines. An empty result (no matching refs) is not an error.
func (m Mirror) lsRemote(ctx context.Context, pattern string) ([]string, error) {
	var buf bytes.Buffer
	if err := runGit(ctx, "", &buf, "ls-remote", m.URL, pattern); err != nil {
		return nil, fmt.Errorf("git: ls-remote %s %s: %w", m.URL, pattern, err)
	}
	var lines []string
	sc := bufio.NewScanner(&buf)
	for sc.Scan() {
		if line := strings.TrimSpace(sc.Text()); line != "" {
			lines = append(lines, line)
		}
	}
	if err := sc.Err(); err != nil {
		return nil, fmt.Errorf("git: read ls-remote output: %w", err)
	}
	return lines, nil
}

// shaForRef returns the object id of an exact ref name in ls-remote output,
// or "".
func shaForRef(lines []string, ref string) string {
	for _, line := range lines {
		fields := strings.Fields(line)
		if len(fields) >= 2 && fields[1] == ref {
			return fields[0]
		}
	}
	return ""
}

// runGit executes a command with stderr captured for error reporting. When
// out is nil, stdout is discarded.
func runGit(ctx context.Context, dir string, out io.Writer, args ...string) error {
	cmd := exec.CommandContext(ctx, "git", args...)
	if dir != "" {
		cmd.Dir = dir
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if out != nil {
		cmd.Stdout = out
	}
	if err := cmd.Run(); err != nil {
		detail := strings.TrimSpace(stderr.String())
		if detail != "" {
			return fmt.Errorf("git %s: %w: %s", strings.Join(args, " "), err, detail)
		}
		return fmt.Errorf("git %s: %w", strings.Join(args, " "), err)
	}
	return nil
}
