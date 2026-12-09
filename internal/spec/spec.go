// Package spec holds the two plain value types shared by the config, the
// deployment record, and the reconciler: how a project's source becomes a release
// (Build) and how that release runs (Run).
//
// It is a leaf package with no dependencies. It exists so that the config file
// and the persisted deployment record can speak the same shape without config
// importing store or store importing config. The reconciler reads build and run
// from the record, which is the request's, not the config's, once a deployment
// exists.
//
// Both are argv arrays, never shell strings: no shell may sit between systemd
// and the application (docs/09-decisions.md).
package spec

// Build describes how a project's source becomes a release.
type Build struct {
	// Command is the build, argv, optional: a checkout with no build command
	// still "builds".
	Command []string `json:"command,omitempty"`
	// Before runs before Command in the same checkout, argv, optional.
	Before []string `json:"before,omitempty"`
}

// Run describes how a release runs. Command is the process, argv, optional.
type Run struct {
	// Command is the process, argv, optional.
	Command []string `json:"command,omitempty"`
	// Ports is how many consecutive ports to allocate; the first is PORT0 and
	// the node fronts it.
	Ports int `json:"ports"`
	// Health is an optional readiness path (HTTP GET) used by the probe.
	Health string `json:"health,omitempty"`
	// Env is non-secret environment declared in config: passed to the unit as
	// literal systemd-run --setenv values and available to run.command as
	// ${NAME} placeholders. It is for configuration, not secrets — a value
	// written this way is visible to `systemctl show` and to every user on the
	// box. Secrets stay in the per-deployment env file, read by the process
	// through EnvironmentFile=.
	Env map[string]string `json:"env,omitempty"`
}

// MergeBuild layers over onto base for the fields over declares: a nil
// Command or Before inherits base's, and an explicitly empty (non-nil) slice
// cancels it. It is how a create request's build layers over a project's
// overrides, and a project's overrides over the host defaults.
func MergeBuild(base, over Build) Build {
	if over.Command != nil {
		base.Command = over.Command
	}
	if over.Before != nil {
		base.Before = over.Before
	}
	return base
}

// MergeRun is MergeBuild for Run: a nil Command inherits, a zero Ports
// inherits, an empty Health inherits, and env is merged key by key with over
// winning.
func MergeRun(base, over Run) Run {
	if over.Command != nil {
		base.Command = over.Command
	}
	if over.Ports != 0 {
		base.Ports = over.Ports
	}
	if over.Health != "" {
		base.Health = over.Health
	}
	base.Env = MergeEnv(base.Env, over.Env)
	return base
}

// MergeEnv layers over onto base, key by key, and returns a new map (or nil
// when both are empty). A key declared in over wins over the same key in base;
// an absent key inherits. It is how a create request's run.env layers over the
// project's from projects.json, and how the project's layers over the host default.
func MergeEnv(base, over map[string]string) map[string]string {
	if len(over) == 0 {
		return base
	}
	out := make(map[string]string, len(base)+len(over))
	for k, v := range base {
		out[k] = v
	}
	for k, v := range over {
		out[k] = v
	}
	return out
}
