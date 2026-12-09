package reconcile

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/drewlyton/taildeploy/internal/nodes"
	"github.com/drewlyton/taildeploy/internal/store"
)

// errRecoverTerminal aborts a recover write when the record turned terminal
// between the recovery read and the update. It is a no-op, never an error.
var errRecoverTerminal = errors.New("reconcile: record is terminal")

// Recover converges the system after the daemon starts (docs/07 invariant 7).
// It is the restart half of "keep it up to date": before the daemon serves, it
// walks every deployment, decides from the record and systemd's own view of the
// application unit whether it is actually active, and either leaves it, starts
// it from the record, or records honestly that it is not running.
//
// The rules, per record:
//
//   - stopped and failed are terminal and authoritative. Recovery never revives
//     them (docs/07 invariant 2): a deliberate stop, or a failure the operator
//     has seen, is not undone by a restart. A failed deployment's release is
//     left running if it is (docs/07 invariant 1).
//   - live means the deployment is meant to be up. If the application unit is
//     active it is left untouched; if it is not, it is brought up through the
//     same path creation uses, reading project/ref/build/run from the record.
//   - building and starting describe an operation that was in flight when the
//     previous process died. There is no operation now. If a release is somehow
//     still active under one (the daemon died mid-swap), converge it to the ref;
//     otherwise the record is marked stopped and any leftover units are stopped,
//     because the state is a lie and "not actually active" is the honest thing
//     to record.
//
// Recovery logs and continues past a single deployment's failure: one bad
// deployment must not stop the daemon. It returns an error only when the store
// itself cannot be listed.
func (o *Orchestrator) Recover(ctx context.Context) error {
	ds, err := o.store.List()
	if err != nil {
		return fmt.Errorf("reconcile: recover: %w", err)
	}
	for _, d := range ds {
		if err := o.recoverOne(ctx, d); err != nil {
			o.logf("reconcile: recover %s: %v", d.Name, err)
		}
	}
	return nil
}

func (o *Orchestrator) recoverOne(ctx context.Context, d store.Deployment) error {
	// Terminal and authoritative: never revived. This case must come first so a
	// restart cannot restart or relabel a stopped/failed deployment.
	switch d.State {
	case store.StateStopped, store.StateFailed:
		return nil
	}

	// A deployment is re-driven from its record: the persisted project URL, ref,
	// build, and run are enough, even if the project has since been removed from
	// projects.json. Only a record that carries no URL at all and names a project that
	// is no longer configured cannot be re-driven, and is honestly recorded not
	// running.
	project, ok := o.projectFor(d)
	if !ok {
		o.logf("reconcile: recover %s: project %q is unrecorded and no longer configured; marking stopped", d.Name, d.Project)
		return o.recoverStopped(ctx, d.Name)
	}

	active, err := o.AppActive(ctx, d.Name)
	if err != nil {
		return fmt.Errorf("probe app unit: %w", err)
	}

	switch d.State {
	case store.StateLive:
		if active {
			// Already converged: the release is running. Leave it alone.
			return nil
		}
		if d.Temporary {
			// A temporary deployment is a preview and must not outlive a
			// reboot. At start its transient unit is gone, so it is honestly
			// recorded stopped — resumable, with its URL and block — rather than
			// brought back. This is the one place a temporary deployment is
			// treated differently from a persistent one on recovery.
			o.logf("reconcile: %s: temporary and not active after start; stopping", d.Name)
			return o.recoverStopped(ctx, d.Name)
		}
		// Meant to be up but is not. Start it from the record. This is also
		// what brings a persistent deployment back after a reboot, through the
		// same path creation uses: the node is re-read, the URL never predicted.
		o.logf("reconcile: %s: live but app unit inactive; starting", d.Name)
		_, err := o.up(ctx, project, d.Ref, d.Name, upRequest{})
		return err

	default:
		// building or starting: an operation in flight when the daemon died.
		if active {
			// A release is still running under a mid-flight state. Do not guess
			// which commit it is: converge the ref and let up decide.
			o.logf("reconcile: %s: %s but app unit active; converging", d.Name, d.State)
			_, err := o.up(ctx, project, d.Ref, d.Name, upRequest{})
			return err
		}
		o.logf("reconcile: %s: %s with no active app; marking stopped", d.Name, d.State)
		return o.recoverStopped(ctx, d.Name)
	}
}

// recoverStopped records a deployment as stopped and stops any units it left
// behind, so a record that says stopped is not contradicted by a node still
// fronting a dead port. The app is stopped best-effort (stopping is
// idempotent). The write re-checks under the store lock and aborts if the
// record became terminal, so a recovery write can never relabel a deliberate
// stop.
func (o *Orchestrator) recoverStopped(ctx context.Context, name string) error {
	o.stopApp(ctx, name)
	if err := o.nodes.Down(ctx, nodes.Spec{Deployment: name, Name: name}); err != nil {
		o.logf("reconcile: recover %s: stopping node: %v", name, err)
	}

	stopped, err := o.store.Update(name, false, func(cur *store.Deployment) error {
		if cur.State.Terminal() {
			return errRecoverTerminal
		}
		cur.State = store.StateStopped
		cur.Error = ""
		cur.UpdatedAt = time.Now()
		return nil
	})
	if errors.Is(err, errRecoverTerminal) {
		return nil
	}
	if err != nil {
		return err
	}
	o.emit(stopped)
	return nil
}
