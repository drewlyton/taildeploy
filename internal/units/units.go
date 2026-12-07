// Package units starts and stops the systemd user units that make up a
// deployment: a tssp node and the application it fronts.
//
// This package is the only place that knows how to shell out to systemd-run,
// systemctl, and journalctl. Everything above it (internal/nodes and
// internal/reconcile) talks to the Manager interface, so the orchestrator can
// be tested with a fake and no systemd or tailnet exists in the tests.
package units

import (
	"context"
	"errors"
)

// Kind tags a deployment by how it is served. Phase 1 builds only
// KindProcess; the other kinds share the type so templates render uniformly.
type Kind string

const (
	KindProcess  Kind = "process"
	KindStatic   Kind = "static"
	KindExternal Kind = "external"
)

// NodeSpec is everything needed to start the tssp node unit for one
// deployment. It is deliberately plain: nothing here imports internal/config.
type NodeSpec struct {
	Deployment, Name           string
	Port                       int
	StateDir, AuthKeyFile, Tag string
	Identity, Ephemeral        bool
}

// UnitName is the systemd unit name for the node.
func (s NodeSpec) UnitName() string { return "taildeploy-" + s.Deployment + "-node" }

// AppSpec is everything needed to start the application unit. Env holds the
// values exported to the process: PORT0.., PORT, DATA, PUBLIC_URL.
type AppSpec struct {
	Deployment, WorkingDir string
	Args                   []string
	Env                    map[string]string // PORT0.., PORT, DATA, PUBLIC_URL
	EnvFile                string
	MemoryMax, CPUQuota    string
	TasksMax               int
	Persistent             bool
}

// UnitName is the systemd unit name for the application.
func (s AppSpec) UnitName() string { return "taildeploy-" + s.Deployment + "-app" }

// ErrUnitNotFound reports that a systemd unit does not exist. The Phase 1
// transient manager treats an absent unit as success for Stop (stopping is
// idempotent) and reports it from Remove (clearing failed state is only
// meaningful for a unit that exists). The persistent-unit path will use it
// more broadly.
var ErrUnitNotFound = errors.New("unit not found")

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
	Journal(ctx context.Context, unit string, lines int) ([]string, error)
	// Follow streams a unit's journal scoped to its CURRENT invocation. It
	// emits up to tail historical lines (newest last) then follows (-f until
	// ctx ends), calling sink once per complete line. sink errors stop the
	// stream and are returned. Returned via ctx.Err() when cancelled; nil at
	// natural end.
	Follow(ctx context.Context, unit string, tail int, sink func(string) error) error
	Remove(ctx context.Context, unit string) error
}
