// Package gc reclaims the disk a project's releases occupy.
//
// A release is <buildsDir>/<project>/<commit>, a full checkout plus whatever
// the build wrote into it, and it is kept forever unless something removes it.
// This package removes one only when it is unreachable: no deployment record
// and no in-flight build refers to it. That is the whole policy — reachability,
// not age — so a record keeps its release for as long as the record exists, and
// a stopped or failed deployment can still be resumed or rolled back without a
// rebuild.
//
// Deletion is reachability, not reference counting, so it is safe to run
// repeatedly and safe to interrupt: Plan is pure, and Sweep renames a release
// into a trash directory before removing it, so a crash mid-delete leaves the
// release whole and recoverable rather than half-erased.
package gc

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"

	"github.com/drewlyton/taildeploy/internal/build"
	"github.com/drewlyton/taildeploy/internal/fsutil"
)

// Refs answers what is still in use. A nil function answers false for every
// release.
type Refs struct {
	// Referenced reports whether a deployment record points at the release
	// <project>/<commit> — the commit it is running, or the one it is trying to
	// build.
	Referenced func(project, commit string) bool
	// Building reports whether a build for <project>/<commit> is in flight.
	Building func(project, commit string) bool
}

func (r Refs) referenced(project, commit string) bool {
	return r.Referenced != nil && r.Referenced(project, commit)
}

func (r Refs) building(project, commit string) bool {
	return r.Building != nil && r.Building(project, commit)
}

// Decision is one release that is collectable, and why.
type Decision struct {
	Release build.Release
	Reason  string
}

// Reasons a release is collectable. They are stable so a caller can count or
// filter by them.
const (
	ReasonIncomplete   = "incomplete"   // no .built marker: a failed or interrupted build
	ReasonUnreferenced = "unreferenced" // complete, but no record or build names it
)

// Plan returns the releases to delete, in the order given.
//
// A release is kept when a build is in flight for it. Otherwise it is
// collectable when it has no .built marker — an interrupted or failed build is
// never reusable and is redone on demand, so a record that still names it does
// not pin it — or when it is complete and nothing refers to it.
//
// Plan reads nothing and deletes nothing; it is the policy alone.
func Plan(releases []build.Release, refs Refs) []Decision {
	var out []Decision
	for _, r := range releases {
		switch {
		case refs.building(r.Project, r.Commit):
			// A build is writing it; never touch it.
		case !r.Built:
			out = append(out, Decision{Release: r, Reason: ReasonIncomplete})
		case refs.referenced(r.Project, r.Commit):
			// A record still points at it; keep it while the record exists.
		default:
			out = append(out, Decision{Release: r, Reason: ReasonUnreferenced})
		}
	}
	return out
}

// Result reports what one Sweep did.
type Result struct {
	Scanned   int   // releases seen
	Deleted   int   // releases removed
	Freed     int64 // bytes removed, measured before deletion
	Decisions []Decision
}

// Sweep lists buildsDir, plans, and deletes the collectable releases. It also
// removes a leftover build scratch directory from a release that stays, and
// finalizes deletes a previous crash interrupted by clearing trashDir first and
// last.
//
// Deletion renames a release into trashDir before removing it: a rename is
// atomic within a filesystem, so an interrupted delete leaves the release whole
// under trash and the next Sweep finishes it, rather than leaving a directory
// with no .built marker that a later build would have to redo from scratch. If
// the rename fails (a builds dir and a state dir on different filesystems, for
// instance) the release is removed directly.
//
// A per-release error is logged and skipped, not returned: one undeletable
// release must not stop the sweep. logf may be nil.
func Sweep(buildsDir, trashDir string, refs Refs, logf func(format string, a ...any)) (Result, error) {
	if logf == nil {
		logf = func(string, ...any) {}
	}
	var res Result

	// Finish what a previous interrupted sweep started. Anything in trash was
	// already decided collectable, so removing it now can never delete a live
	// release.
	if err := os.RemoveAll(trashDir); err != nil {
		return res, fmt.Errorf("gc: clear trash %s: %w", trashDir, err)
	}

	releases, err := build.List(buildsDir)
	if err != nil {
		return res, err
	}
	res.Scanned = len(releases)

	// A scratch dir can outlive a build only when the process was killed
	// between the last file write and build.Run's own cleanup. That release may
	// still be usable, so remove only the scratch, not the release.
	for _, r := range releases {
		if refs.building(r.Project, r.Commit) {
			continue
		}
		_ = os.RemoveAll(filepath.Join(r.Path, build.ScratchDirName))
	}

	res.Decisions = Plan(releases, refs)
	projects := map[string]bool{}
	for _, d := range res.Decisions {
		freed, err := remove(buildsDir, trashDir, d.Release)
		if err != nil {
			logf("gc: %s (%s): %v", d.Release.Path, d.Reason, err)
			continue
		}
		res.Deleted++
		res.Freed += freed
		projects[d.Release.Project] = true
	}

	// Remove project directories the sweep emptied; os.Remove fails on a
	// directory that is not empty, which is the desired behaviour.
	for _, p := range sortedKeys(projects) {
		_ = os.Remove(filepath.Join(buildsDir, p))
	}

	if err := os.RemoveAll(trashDir); err != nil {
		logf("gc: clear trash %s: %v", trashDir, err)
	}

	if res.Deleted > 0 || res.Scanned > 0 {
		logf("gc: released %d of %d releases, freed %s", res.Deleted, res.Scanned, HumanBytes(res.Freed))
	}
	return res, nil
}

// remove deletes release r and returns the bytes it occupied. It renames the
// release under trashDir/<project>/<commit> first; when that fails it removes
// the release in place.
func remove(buildsDir, trashDir string, r build.Release) (int64, error) {
	// Refuse to touch anything that is not exactly <buildsDir>/<project>/<commit>,
	// so a malformed Release can never delete outside the builds dir.
	if filepath.Dir(filepath.Dir(r.Path)) != filepath.Clean(buildsDir) {
		return 0, fmt.Errorf("refusing path outside builds dir")
	}
	freed, err := dirSize(r.Path)
	if err != nil {
		// A size we could not measure must not stop the deletion.
		freed = 0
	}

	target := filepath.Join(trashDir, r.Project, r.Commit)
	if err := fsutil.MkdirAll(filepath.Dir(target), 0o755); err == nil {
		if err := os.Rename(r.Path, target); err == nil {
			return freed, os.RemoveAll(target)
		}
	}
	return freed, os.RemoveAll(r.Path)
}

// dirSize returns the total size in bytes of the regular files under root.
func dirSize(root string) (int64, error) {
	var total int64
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.Type().IsRegular() {
			if info, err := d.Info(); err == nil {
				total += info.Size()
			}
		}
		return nil
	})
	return total, err
}

// HumanBytes formats a byte count for a log line.
func HumanBytes(n int64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := int64(unit), 0
	for m := n / unit; m >= unit; m /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %ciB", float64(n)/float64(div), "KMGTPE"[exp])
}

func sortedKeys(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
