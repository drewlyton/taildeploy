// Package git resolves remote refs and materializes a work tree at a ref by
// fetching exactly that one ref.
//
// The daemon needs two things that can only be obtained by shelling out to
// git: the commit a ref points to right now (Resolve), and the files at that
// ref (Materialize). Both talk to the remote directly. There is no local
// mirror and no per-repository state under the state directory: Resolve asks
// the remote with ls-remote, which needs no local repository at all, and
// Materialize fetches the one ref it was given, at depth 1, into a fresh work
// tree.
//
// A local mirror used to sit between the two, so that a build could not race a
// moving remote ref. A depth-1 fetch of a single ref does the same job with no
// per-project state and no download of every other branch. See
// docs/09-decisions.md, "Fetch one ref, shallow; no mirror".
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
	"strings"
)

// ErrNoRef is returned by Resolve when no candidate ref exists on the remote.
var ErrNoRef = errors.New("git: ref not found")

// Remote names a remote repository. It carries only a URL, because every
// operation talks to the remote: there is no local clone to create, open, or
// keep up to date.
type Remote struct {
	URL string
}

// Resolved is the outcome of Resolve: the object id the remote currently has
// for a ref, and the exact remote ref name it matched. The ref name is what
// Materialize needs, because fetching "refs/heads/main" is not the same as
// fetching a bare "main" (a branch and a tag may share the short name).
type Resolved struct {
	SHA string
	Ref string
}

// Resolve returns the object id the remote currently has for ref, and the
// exact remote ref it matched.
//
// It asks the remote (there is no local object store to ask instead) so the
// answer is always current. A bare name is matched as refs/heads/<ref> and
// then refs/tags/<ref>, so both "main" and "refs/heads/main" resolve and a
// branch wins over a same-named tag; a fully qualified refs/... is matched
// verbatim. The returned ref names are compared exactly, so a glob
// metacharacter in the ref cannot match something else. If none exist, Resolve
// returns ErrNoRef.
func (m Remote) Resolve(ctx context.Context, ref string) (Resolved, error) {
	candidates := []string{ref}
	if !strings.HasPrefix(ref, "refs/") {
		candidates = []string{"refs/heads/" + ref, "refs/tags/" + ref}
	}

	var lines []string
	for _, c := range candidates {
		l, err := m.lsRemote(ctx, c)
		if err != nil {
			return Resolved{}, err
		}
		lines = append(lines, l...)
	}
	// Preference order is head then tag, applied by exact match here rather
	// than relying on ls-remote's sort order.
	for _, c := range candidates {
		if sha := shaForRef(lines, c); sha != "" {
			return Resolved{SHA: sha, Ref: c}, nil
		}
	}
	return Resolved{}, ErrNoRef
}

// RemoteHeads lists the remote's branch names, without the refs/heads/
// prefix.
func (m Remote) RemoteHeads(ctx context.Context) ([]string, error) {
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
// which is the only way to learn HEAD's target without a full clone.
//
// It returns ErrNoRef for a remote with no HEAD (for example an empty
// repository), because such a remote has no branch a deployment could track.
func (m Remote) DefaultBranch(ctx context.Context) (string, error) {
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

// Materialize produces a work tree of ref at dest, fetching exactly that one
// ref from url at depth 1.
//
// dest must be absent or empty; anything else is refused so materializing can
// never overwrite a previous release in place. An empty repository is
// initialized at dest, the ref is fetched shallowly, and FETCH_HEAD is checked
// out detached. The commit that was actually fetched is then read back with
// `git rev-parse HEAD` and returned, so the caller records what was really
// checked out rather than what Resolve predicted: the ref may have moved
// between Resolve and this fetch, and that is not an error — the caller builds
// and records what the fetch returned.
//
// The .git directory is deliberately left in place. An application that runs
// `git rev-parse --show-toplevel` from its release, to find its own source
// root, depends on it; the release is a real work tree, not an export.
func Materialize(ctx context.Context, url, ref, dest string) (string, error) {
	entries, err := os.ReadDir(dest)
	switch {
	case err == nil && len(entries) > 0:
		return "", fmt.Errorf("git: materialize destination %s is not empty", dest)
	case err != nil && !errors.Is(err, os.ErrNotExist):
		return "", fmt.Errorf("git: inspect materialize destination %s: %w", dest, err)
	}

	if err := runGit(ctx, "", nil, "init", "--quiet", dest); err != nil {
		return "", fmt.Errorf("git: init %s: %w", dest, err)
	}
	if err := runGit(ctx, dest, nil, "fetch", "--depth=1", url, ref); err != nil {
		return "", fmt.Errorf("git: fetch %s %s: %w", url, ref, err)
	}
	if err := runGit(ctx, dest, nil, "checkout", "--detach", "FETCH_HEAD"); err != nil {
		return "", fmt.Errorf("git: checkout FETCH_HEAD in %s: %w", dest, err)
	}

	var buf bytes.Buffer
	if err := runGit(ctx, dest, &buf, "rev-parse", "HEAD"); err != nil {
		return "", fmt.Errorf("git: rev-parse HEAD in %s: %w", dest, err)
	}
	sha := strings.TrimSpace(buf.String())
	if sha == "" {
		return "", fmt.Errorf("git: rev-parse HEAD in %s returned nothing", dest)
	}
	return sha, nil
}

// lsRemote runs `git ls-remote <url> <pattern>` and returns the non-empty
// output lines. An empty result (no matching refs) is not an error.
func (m Remote) lsRemote(ctx context.Context, pattern string) ([]string, error) {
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
