package reconcile

import (
	"context"
	"errors"
	"fmt"

	"github.com/drewlyton/taildeploy/internal/git"
	"github.com/drewlyton/taildeploy/internal/store"
	"github.com/drewlyton/taildeploy/internal/units"
)

// pollable reports whether the poll loop owns a record: it must be tracked (a
// branch is set and the reconciler watches it) and in a state that means "meant
// to be running".
//
// stopped is a deliberate stop and is never revived by the poll (docs/07
// invariant 2). building and starting describe an operation in flight and are
// owned by the per-name slot that is running them, so the poll never races
// them. That leaves live (a release that should be up) and failed (a tracked
// ref whose last converge failed); failed is included so a fixed commit is
// picked up on the next push rather than needing a manual redeploy.
func pollable(d store.Deployment) bool {
	if !d.Tracked {
		return false
	}
	return d.State == store.StateLive || d.State == store.StateFailed
}

// AppActive reports whether the application unit for name is currently active
// (systemctl --user is-active behind the units seam). It is the daemon's
// definition of a deployment that is "actually active": the release is
// running under systemd right now. A deployment with no unit reports false.
func (o *Orchestrator) AppActive(ctx context.Context, name string) (bool, error) {
	return o.units.Active(ctx, units.AppUnitName(name))
}

// Converge brings a tracked deployment to its ref's current commit through the
// same build-then-swap path creation and redeploy use. It is the poll loop's
// one operation and is deliberately "converge this deployment", not "build this
// commit": the ref is resolved when Converge runs, so a queued converge that
// was scheduled for an older commit converges to whatever the ref points at by
// the time it runs. That is what makes a newer commit supersede a queued older
// one (docs/07 invariant 3).
//
// Converge re-reads the record first and is a no-op when the record is gone,
// untracked, in a state the poll does not own (stopped, building, starting), or
// already at the ref's commit. Only a real move goes through up, which rebuilds
// only when the .built marker is missing and reuses the node and its URL.
func (o *Orchestrator) Converge(ctx context.Context, name string) (store.Deployment, error) {
	d, err := o.store.Get(name)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			// A concurrent delete won. Nothing to converge.
			return store.Deployment{}, nil
		}
		return store.Deployment{}, fmt.Errorf("reconcile: converge %q: %w", name, err)
	}
	if !pollable(d) {
		return d, nil
	}

	// A temporary deployment whose deadline has passed is stopped, not
	// rebuilt, even if its ref moved in the same tick. StopExpired re-reads and
	// stops through the same path an explicit stop takes, keeping the record,
	// the URL, and the port block so it can be resumed.
	if d.Expired(o.now()) {
		return d, o.StopExpired(ctx, name)
	}

	project, ok := o.projectFor(d)
	if !ok {
		return d, fmt.Errorf("reconcile: converge %q: unknown project %q and no recorded URL", name, d.Project)
	}

	// Resolve the ref against the remote to get the desired commit. There is
	// no mirror: Resolve is a plain ls-remote and never needs a local object
	// store. (It may issue one ls-remote per candidate, so up to two for a bare
	// branch name.)
	resolved, err := git.Remote{URL: project.URL}.Resolve(ctx, d.Ref)
	if err != nil {
		return d, fmt.Errorf("reconcile: converge %q: resolve %s: %w", name, d.Ref, err)
	}
	if resolved.SHA == d.Commit {
		return d, nil // converged
	}

	o.logf("reconcile: %s: %s moved %s -> %s", name, d.Ref, shortSHA(d.Commit), shortSHA(resolved.SHA))
	return o.up(ctx, project, d.Ref, name, upRequest{})
}

// shortSHA abbreviates a commit for a log line, tolerating an empty or short
// value.
func shortSHA(sha string) string {
	if len(sha) > 7 {
		return sha[:7]
	}
	return sha
}
