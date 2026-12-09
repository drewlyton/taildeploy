package reconcile

import (
	"context"
	"errors"
	"fmt"

	"github.com/drewlyton/taildeploy/internal/store"
)

// ErrNotStopped is returned by BeginResume when the record is not in the
// stopped state: a resume is meaningful only for a deliberately stopped
// deployment. It is exported so the API can map the failure to a 409 conflict
// by error identity rather than by re-reading the record, which a concurrent
// stop or delete can have changed by the time the re-read runs.
var ErrNotStopped = errors.New("reconcile: deployment is not stopped")

// BeginResume is the one write that may leave a deliberately stopped
// deployment. It atomically claims a stopped record for revival by moving it to
// building, so the caller can dispatch the build that brings it back. It is the
// explicit user action made explicit in code: the poll, recovery, Redeploy, and
// Up itself never call it, and they all still refuse a stopped record, so a
// deliberate stop is reversed only by a resume (docs/07 invariant 2, docs/09
// "A converge never revives a stop; revival is explicit").
//
// The state guard runs inside store.Update's mutation while both the process
// mutex and the store lockfile are held, so two concurrent resumes cannot both
// claim the record: exactly one leaves stopped.
//
// The node, URL, and port block are untouched here — Resume reuses them — so the
// claimed record still carries the URL the UI should keep showing.
func (o *Orchestrator) BeginResume(name string) (store.Deployment, error) {
	now := o.now()
	var current store.State
	claimed, err := o.store.Update(name, true, func(cur *store.Deployment) error {
		current = cur.State
		if cur.State != store.StateStopped {
			return ErrNotStopped
		}
		cur.State = store.StateBuilding
		cur.Error = ""
		cur.UpdatedAt = now
		return nil
	})
	if err != nil {
		if errors.Is(err, ErrNotStopped) {
			return store.Deployment{}, fmt.Errorf("reconcile: resume %q: state %q is not stopped: %w", name, current, ErrNotStopped)
		}
		return store.Deployment{}, fmt.Errorf("reconcile: resume %q: %w", name, err)
	}
	o.emit(claimed)
	return claimed, nil
}

// Resume carries out a claimed revival: it brings the deployment back up through
// the same build-then-swap path Up uses, reading project, ref, build, and run from
// the record, so the stored port block, node state, and URL are all reused and
// the URL does not change. It is the continuation of BeginResume, which must
// have run first: on its own Resume cannot revive a stop, because up still
// refuses a stopped record (TestResumeWithoutClaimDoesNotRevive).
//
// It is not forced. A release already built for the resolved commit is reused,
// and the ref is re-resolved, so a branch that moved while the deployment was
// stopped is rebuilt on the way back — the same convergence a poll would do.
//
// A stop that lands after the claim, or during this call, still wins: up's
// step-7 guard refuses a stopped record, so an explicit resume never reverses a
// later deliberate stop.
//
// A resume is a deliberate start, so a temporary deployment whose deadline has
// already passed gets a fresh window from its recorded ttl_days; the automatic
// paths (the poll and recovery) never renew.
func (o *Orchestrator) Resume(ctx context.Context, name string) (store.Deployment, error) {
	rec, err := o.store.Get(name)
	if err != nil {
		return store.Deployment{}, fmt.Errorf("reconcile: resume %q: %w", name, err)
	}
	project, ok := o.projectFor(rec)
	if !ok {
		return store.Deployment{}, fmt.Errorf("reconcile: resume %q: unknown project %q and no recorded URL", name, rec.Project)
	}
	return o.up(ctx, project, rec.Ref, name, upRequest{renewTTL: true})
}
