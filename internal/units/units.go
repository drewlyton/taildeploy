// Package units starts and stops the systemd user units that make up a
// deployment: a tssp node and the application it fronts.
//
// This package is the only place that knows how to shell out to systemd-run,
// systemctl, and journalctl. Everything above it (internal/nodes and
// internal/reconcile) talks to the Manager interface, so the orchestrator can
// be tested with a fake and no systemd or tailnet exists in the tests.
package units

import "context"

// NodeSpec is everything needed to start the tssp node unit for one
// deployment. It is deliberately plain: nothing here imports internal/config.
type NodeSpec struct {
	Deployment, Name           string
	Port                       int
	StateDir, AuthKeyFile, Tag string
	Identity, Ephemeral        bool
}

// UnitName is the systemd unit name for the node.
func (s NodeSpec) UnitName() string { return NodeUnitName(s.Deployment) }

// NodeUnitName is the systemd unit name for a deployment's node. It lets a
// caller that holds only the deployment name ask without building a NodeSpec.
func NodeUnitName(deployment string) string { return "taildeploy-" + deployment + "-node" }

// AppSpec is everything needed to start the application unit. Env holds the
// values exported to the process: the process-derived PORT0.., PORT, DATA,
// PUBLIC_URL (and RELEASE/SRC) plus anything a deployment declared in run.env,
// which wins over a process-derived entry of the same name.
type AppSpec struct {
	Deployment, WorkingDir string
	Args                   []string
	Env                    map[string]string // PORT0.., PORT, DATA, PUBLIC_URL, declared env
	EnvFile                string
	MemoryMax, CPUQuota    string
	TasksMax               int
}

// UnitName is the systemd unit name for the application.
func (s AppSpec) UnitName() string { return AppUnitName(s.Deployment) }

// AppUnitName is the systemd unit name for a deployment's application. It lets
// a caller that holds only the deployment name ask without building an AppSpec.
func AppUnitName(deployment string) string { return "taildeploy-" + deployment + "-app" }

// Manager shells out to systemd on behalf of the rest of the daemon. It is
// the seam that keeps internal/nodes and internal/reconcile testable without
// systemd and without a tailnet.
type Manager interface {
	RunNode(ctx context.Context, s NodeSpec) error
	RunApp(ctx context.Context, s AppSpec) error
	Stop(ctx context.Context, unit string) error
	// Restart restarts a running unit (systemctl --user restart). A unit
	// that is not loaded is an error.
	Restart(ctx context.Context, unit string) error
	Active(ctx context.Context, unit string) (bool, error)
	// Journal returns the most recent lines of a unit's journal scoped to its
	// CURRENT invocation. Use it for anything that must never see a previous
	// run's output, such as a node's "ready: " line.
	Journal(ctx context.Context, unit string, lines int) ([]string, error)
	// JournalUnit returns the most recent lines of a unit's journal by unit
	// name, with NO invocation filter. It exists for the application log of a
	// deployment that has stopped, where the last output the unit name
	// produced is exactly what is wanted. Never use it in place of Journal for
	// a node's ready line (docs/00, "Journal reads are invocation-scoped").
	JournalUnit(ctx context.Context, unit string, lines int) ([]string, error)
	// Follow streams a unit's journal scoped to its CURRENT invocation. It
	// emits up to tail historical lines (newest last) then follows (-f until
	// ctx ends), calling sink once per complete line. sink errors stop the
	// stream and are returned. Returned via ctx.Err() when cancelled; nil at
	// natural end.
	Follow(ctx context.Context, unit string, tail int, sink func(string) error) error
	// Listeners returns the TCP ports the unit's processes have in the LISTEN
	// state. Sockets are attributed through the unit's cgroup, not MainPID
	// alone, so a helper the application spawned counts as part of the unit. An
	// empty slice means the unit holds no listening socket, or none could be
	// attributed; a non-nil error means the enumeration itself failed, which is
	// not the same as "there is nothing listening".
	Listeners(ctx context.Context, unit string) ([]int, error)
}
