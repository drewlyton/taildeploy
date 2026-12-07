// Package build turns a checked-out commit into a built release directory and
// records the result behind an atomic marker.
//
// A release lives at <buildsDir>/<repo>/<commit>. That directory holds the
// source checkout (in src/, at Spec.Dir) and, once the build commands have
// succeeded, a meta.json description and a .built marker. The marker is the
// only evidence that a build completed: it is written last and atomically, so
// a directory interrupted mid-build is indistinguishable from one that was
// never built, and is rebuilt the next time it is requested.
package build

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const (
	markerName = ".built"
	metaName   = "meta.json"
)

// Spec describes one build: the checkout layout, the commands that produce the
// release, and where the build's output is written.
type Spec struct {
	Root    string    // <buildsDir>/<repo>/<commit>; marker + meta live here
	Dir     string    // Root/src; the checkout to build in
	Ref     string    // the ref being built, recorded in Meta
	Before  []string  // argv, optional, run before Command
	Command []string  // argv, optional, the build itself
	Output  string    // subdir of Dir that is the artifact, optional
	Log     io.Writer // build output; nil discards
}

// Meta records what a completed build produced and when it ran.
type Meta struct {
	Repo       string
	Ref        string
	Commit     string
	StartedAt  time.Time
	FinishedAt time.Time
}

// Result is the outcome of a build, whether freshly run or reused.
type Result struct {
	Dir       string // the checkout directory the build ran in
	OutputDir string // filepath.Join(Dir, Output) when Output != "", else ""
	Meta      Meta
}

// Run builds repo at commit if it has not already been built, and returns the
// result.
//
// The release root is spec.Root when set, otherwise <buildsDir>/<repo>/<commit>.
// If the root's .built marker exists and force is false, the previous result is
// returned without running any command. Otherwise Before then Command are run
// in spec.Dir as literal argv (no shell), inheriting this process's
// environment, with combined output streamed to spec.Log. A non-zero exit
// returns an error carrying the tail of the output and leaves no .built marker,
// so a later Run sees an unbuilt directory. On success meta.json is written
// first and .built last, both atomically.
func Run(ctx context.Context, buildsDir, repo, commit string, spec Spec, force bool) (Result, error) {
	root := spec.Root
	if root == "" {
		root = filepath.Join(buildsDir, repo, commit)
	}
	outputDir := ""
	if spec.Output != "" {
		outputDir = filepath.Join(spec.Dir, spec.Output)
	}

	marker := filepath.Join(root, markerName)
	if !force {
		if _, err := os.Stat(marker); err == nil {
			meta, err := readMeta(filepath.Join(root, metaName))
			if err != nil {
				// A marker without readable meta is still a completed build;
				// rebuild the identity we are sure of and keep the result.
				meta = Meta{Repo: repo, Ref: spec.Ref, Commit: commit}
			}
			return Result{Dir: spec.Dir, OutputDir: outputDir, Meta: meta}, nil
		}
	}

	if err := os.MkdirAll(root, 0o755); err != nil {
		return Result{}, fmt.Errorf("build: create root: %w", err)
	}

	// A forced rebuild invalidates any previous result before the commands
	// run, so a failure leaves no stale .built marker for a later caller to
	// reuse as if freshly built. meta.json goes with it: without a marker it is
	// never read (docs/07 invariant 4).
	if force {
		_ = os.Remove(marker)
		_ = os.Remove(filepath.Join(root, metaName))
	}

	meta := Meta{
		Repo:      repo,
		Ref:       spec.Ref,
		Commit:    commit,
		StartedAt: time.Now(),
	}

	sink := newCombiner(spec.Log)
	for _, argv := range [][]string{spec.Before, spec.Command} {
		if len(argv) == 0 {
			continue
		}
		if err := runCommand(ctx, spec.Dir, argv, sink); err != nil {
			return Result{}, err
		}
	}

	meta.FinishedAt = time.Now()

	data, err := json.MarshalIndent(meta, "", "  ")
	if err != nil {
		return Result{}, fmt.Errorf("build: encode meta: %w", err)
	}
	if err := writeFileAtomic(filepath.Join(root, metaName), data); err != nil {
		return Result{}, fmt.Errorf("build: write meta: %w", err)
	}
	if err := writeFileAtomic(marker, nil); err != nil {
		return Result{}, fmt.Errorf("build: write marker: %w", err)
	}

	return Result{Dir: spec.Dir, OutputDir: outputDir, Meta: meta}, nil
}

// Exists reports whether <buildsDir>/<repo>/<commit>/.built exists.
func Exists(buildsDir, repo, commit string) bool {
	_, err := os.Stat(filepath.Join(buildsDir, repo, commit, markerName))
	return err == nil
}

// runCommand runs argv in dir, streaming combined stdout/stderr to sink. A
// non-zero exit returns an error that includes the tail of the combined
// output.
func runCommand(ctx context.Context, dir string, argv []string, sink *combiner) error {
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.Dir = dir
	cmd.Stdout = sink
	cmd.Stderr = sink
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("build: %s: %w\n%s", strings.Join(argv, " "), err, strings.TrimRight(sink.String(), "\n"))
	}
	return nil
}

// combiner writes each chunk to an optional sink while keeping only the last
// few kilobytes, so a failed build's error can quote the tail of its output.
// It is safe for stdout and stderr copies to share one instance.
type combiner struct {
	mu     sync.Mutex
	w      io.Writer
	tail   []byte
	maxLen int
}

func newCombiner(w io.Writer) *combiner {
	return &combiner{w: w, maxLen: 4096}
}

func (c *combiner) Write(p []byte) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.w != nil {
		// A log sink that fails must not fail the build.
		_, _ = c.w.Write(p)
	}
	c.tail = append(c.tail, p...)
	if len(c.tail) > c.maxLen {
		copy(c.tail, c.tail[len(c.tail)-c.maxLen:])
		c.tail = c.tail[:c.maxLen]
	}
	return len(p), nil
}

func (c *combiner) String() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return string(c.tail)
}

// readMeta loads the Meta previously written alongside a .built marker.
func readMeta(path string) (Meta, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return Meta{}, err
	}
	var m Meta
	if err := json.Unmarshal(data, &m); err != nil {
		return Meta{}, err
	}
	return m, nil
}

// writeFileAtomic writes data to path via a temp file in the same directory
// followed by rename, so readers never observe a partially-written file.
// path's directory must already exist.
func writeFileAtomic(path string, data []byte) error {
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, filepath.Base(path)+".tmp-*")
	if err != nil {
		return err
	}
	name := tmp.Name()
	defer func() {
		if name != "" {
			_ = os.Remove(name)
		}
	}()

	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(name, path); err != nil {
		return err
	}
	name = ""
	return nil
}

var _ io.Writer = (*combiner)(nil)
