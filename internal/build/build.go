// Package build turns a checked-out commit into a built release directory and
// records the result behind an atomic marker.
//
// A release lives at <buildsDir>/<project>/<commit>. That directory holds the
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

	"github.com/drewlyton/taildeploy/internal/fsutil"
)

const (
	markerName = ".built"
	metaName   = "meta.json"

	// ScratchDirName is the per-build temp directory inside the release root.
	// The build's TMPDIR and GOTMPDIR point here so a killed build's leftovers
	// live inside the release and are reclaimed with it by internal/gc, instead
	// of accumulating in the system temp directory.
	ScratchDirName = ".tmp"
)

// Spec describes one build: the checkout layout, the commands that produce the
// release, and where the build's output is written.
type Spec struct {
	Root    string    // <buildsDir>/<project>/<commit>; marker + meta live here
	Dir     string    // Root/src; the checkout to build in
	Ref     string    // the ref being built, recorded in Meta
	Before  []string  // argv, optional, run before Command
	Command []string  // argv, optional, the build itself
	Log     io.Writer // build output; nil discards
}

// Meta records what a completed build produced and when it ran.
type Meta struct {
	Project    string
	Ref        string
	Commit     string
	StartedAt  time.Time
	FinishedAt time.Time
}

// Result is the outcome of a build, whether freshly run or reused.
type Result struct {
	Dir  string // the checkout directory the build ran in
	Meta Meta
}

// Run builds project at commit if it has not already been built, and returns the
// result.
//
// The release root is spec.Root when set, otherwise <buildsDir>/<project>/<commit>.
// If the root's .built marker exists and force is false, the previous result is
// returned without running any command. Otherwise Before then Command are run
// in spec.Dir as literal argv (no shell), with combined output streamed to
// spec.Log. The commands inherit this process's environment except for the
// three variables a build has to state for itself: TMPDIR and GOTMPDIR, which
// point at the release's scratch dir, and GOFLAGS, which gains -trimpath so the
// shared build cache can be reused across commits (see goFlags). A non-zero
// exit returns an error carrying the tail of the output and leaves no .built
// marker, so a later Run sees an unbuilt directory. On success meta.json is
// written first and .built last, both atomically.
func Run(ctx context.Context, buildsDir, project, commit string, spec Spec, force bool) (Result, error) {
	root := spec.Root
	if root == "" {
		root = filepath.Join(buildsDir, project, commit)
	}

	marker := filepath.Join(root, markerName)
	if !force {
		if _, err := os.Stat(marker); err == nil {
			meta, err := readMeta(filepath.Join(root, metaName))
			if err != nil {
				// A marker without readable meta is still a completed build;
				// rebuild the identity we are sure of and keep the result.
				meta = Meta{Project: project, Ref: spec.Ref, Commit: commit}
			}
			return Result{Dir: spec.Dir, Meta: meta}, nil
		}
	}

	if err := fsutil.MkdirAll(root, 0o755); err != nil {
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

	// The scratch dir lives inside the release root, not the system temp dir.
	// A build that returns normally removes it; a SIGKILLed build leaves it
	// next to the source it was building, where gc removes it with the rest of
	// the interrupted release rather than in /tmp where it outlives the daemon.
	//
	// Its mode is load-bearing: `TMPDIR` here is what the toolchain is handed,
	// and a tool that materializes a cache under it — an napi-rs-backed native
	// binding, for one — refuses a path another account can write. So it is
	// created 0700, and the release root around it is created with
	// internal/fsutil.MkdirAll so that neither the process umask nor a
	// checkout's leading directories (which `git clone` creates 0777 &^ umask)
	// can decide it. The directories above the release root are the operator's;
	// they are dealt with just below.
	scratch := filepath.Join(root, ScratchDirName)
	if err := fsutil.MkdirAll(scratch, 0o700); err != nil {
		return Result{}, fmt.Errorf("build: create scratch: %w", err)
	}
	defer os.RemoveAll(scratch)

	// The check a toolchain makes on TMPDIR walks every directory above it, not
	// just the parent, and a release root's parents above the state dir are the
	// operator's — the install directory the state dir sits in, a home
	// directory — which a login umask of 002 leaves 0775. So the path is
	// mended here, immediately before the toolchain is handed it, and a
	// directory that cannot be mended fails the build by name rather than
	// inside a build step that reports only an exit status.
	sink := newCombiner(spec.Log)
	if changed, err := fsutil.SealPath(scratch); err != nil {
		return Result{}, fmt.Errorf("build: %w", err)
	} else if len(changed) > 0 {
		fmt.Fprintf(sink, "build: cleared write-for-others on %s: this build's TMPDIR is not safe under a directory another account can write\n", strings.Join(changed, ", "))
	}

	meta := Meta{
		Project:   project,
		Ref:       spec.Ref,
		Commit:    commit,
		StartedAt: time.Now(),
	}

	for _, argv := range [][]string{spec.Before, spec.Command} {
		if len(argv) == 0 {
			continue
		}
		if err := runCommand(ctx, spec.Dir, argv, sink, scratch); err != nil {
			return Result{}, err
		}
	}

	meta.FinishedAt = time.Now()

	data, err := json.MarshalIndent(meta, "", "  ")
	if err != nil {
		return Result{}, fmt.Errorf("build: encode meta: %w", err)
	}
	if err := fsutil.WriteFileAtomic(filepath.Join(root, metaName), data); err != nil {
		return Result{}, fmt.Errorf("build: write meta: %w", err)
	}
	if err := fsutil.WriteFileAtomic(marker, nil); err != nil {
		return Result{}, fmt.Errorf("build: write marker: %w", err)
	}

	return Result{Dir: spec.Dir, Meta: meta}, nil
}

// Release describes one <buildsDir>/<project>/<commit> directory. Built is
// whether the .built marker is present; ModTime is the directory's own mtime,
// which tracks the last write to the release root.
type Release struct {
	Project string
	Commit  string
	Path    string
	Built   bool
	ModTime time.Time
}

// List returns every release directory under buildsDir: one project level and
// one commit level. A missing buildsDir is an empty list, not an error. Symlinks
// are not followed and are reported by neither level.
func List(buildsDir string) ([]Release, error) {
	projects, err := os.ReadDir(buildsDir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("build: list %s: %w", buildsDir, err)
	}
	var out []Release
	for _, p := range projects {
		if !p.IsDir() {
			continue
		}
		root := filepath.Join(buildsDir, p.Name())
		commits, err := os.ReadDir(root)
		if err != nil {
			return nil, fmt.Errorf("build: list %s: %w", root, err)
		}
		for _, c := range commits {
			if !c.IsDir() {
				continue
			}
			info, err := c.Info()
			if err != nil {
				return nil, fmt.Errorf("build: stat %s: %w", filepath.Join(root, c.Name()), err)
			}
			path := filepath.Join(root, c.Name())
			_, markerErr := os.Stat(filepath.Join(path, markerName))
			out = append(out, Release{
				Project: p.Name(),
				Commit:  c.Name(),
				Path:    path,
				Built:   markerErr == nil,
				ModTime: info.ModTime(),
			})
		}
	}
	return out, nil
}

// Exists reports whether <buildsDir>/<project>/<commit>/.built exists.
func Exists(buildsDir, project, commit string) bool {
	_, err := os.Stat(filepath.Join(buildsDir, project, commit, markerName))
	return err == nil
}

// MetaFor returns the meta of a completed release at
// <buildsDir>/<project>/<commit>. ok is false when there is no .built marker, or
// the marker has no readable meta (a completed build whose meta was lost still
// runs; only its timestamp is unknown). Callers use it to learn when an
// already-built release was built, which Run only reports for a release it had
// to run commands for.
func MetaFor(buildsDir, project, commit string) (Meta, bool) {
	root := filepath.Join(buildsDir, project, commit)
	if _, err := os.Stat(filepath.Join(root, markerName)); err != nil {
		return Meta{}, false
	}
	meta, err := readMeta(filepath.Join(root, metaName))
	if err != nil {
		return Meta{}, false
	}
	return meta, true
}

// runCommand runs argv in dir, streaming combined stdout/stderr to sink. A
// non-zero exit returns an error that includes the tail of the combined
// output. The command runs with the build's scratch dir as its temporary
// directory and with -trimpath in effect; see goFlags and ScratchDirName.
func runCommand(ctx context.Context, dir string, argv []string, sink *combiner, scratch string) error {
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.Dir = dir
	cmd.Stdout = sink
	cmd.Stderr = sink
	// TMPDIR is what most tools and the linker honor; GOTMPDIR is what the go
	// command checks first, so both point at the release's scratch dir.
	cmd.Env = append(os.Environ(),
		"TMPDIR="+scratch,
		"GOTMPDIR="+scratch,
		"GOFLAGS="+goFlags(os.Getenv("GOFLAGS")),
	)
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("build: %s: %w\n%s", strings.Join(argv, " "), err, strings.TrimRight(sink.String(), "\n"))
	}
	return nil
}

// goFlags is the GOFLAGS a build runs with: whatever was inherited, plus
// -trimpath.
//
// A release is a checkout at <buildsDir>/<project>/<commit>/src, so every commit
// is built at its own absolute path — that is the release model, not an
// accident. The go command bakes the source path into the object it produces,
// which puts the path into the action's cache key as well, and the consequence
// is that a shared build cache can never be reused across two commits: building
// a new commit recompiled and re-stored the whole project even where not one
// line had changed (1.8 GB of cache for one commit of one monorepo). The go
// command's own trim is by age, five days, and every one of those entries was
// hours old, so nothing was ever given back: the host's root filesystem filled
// up and the free-space guard then refused every build with "insufficient
// disk".
//
// -trimpath makes the object a function of the source rather than of where the
// checkout happens to live, so an unchanged package is a cache hit no matter
// which commit is being built. It is also why a release binary no longer
// carries this host's state directory in its debug info.
//
// A project that needs absolute paths in its binary can still say so: GOFLAGS
// set in its own build command overrides this, and an inherited value is kept
// rather than replaced.
func goFlags(inherited string) string {
	fields := strings.Fields(inherited)
	for _, f := range fields {
		if f == "-trimpath" || f == "--trimpath" {
			return inherited
		}
	}
	if len(fields) == 0 {
		return "-trimpath"
	}
	return inherited + " -trimpath"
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

var _ io.Writer = (*combiner)(nil)
