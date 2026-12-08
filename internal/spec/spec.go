// Package spec holds the two plain value types shared by the config, the
// deployment record, and the reconciler: how a repository becomes a release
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

// Build describes how a repository becomes a release.
type Build struct {
	// Command is the build, argv, optional: a checkout with no build command
	// still "builds".
	Command []string `json:"command,omitempty"`
	// Before runs before Command in the same checkout, argv, optional.
	Before []string `json:"before,omitempty"`
	// Output is the subdirectory of the checkout that is the artifact. A
	// non-empty Output makes a deployment `static` by default.
	Output string `json:"output,omitempty"`
}

// Run describes how a release runs. A non-empty Command makes a deployment
// `process`.
type Run struct {
	// Command is the process, argv, optional.
	Command []string `json:"command,omitempty"`
	// Ports is how many consecutive ports to allocate; the first is PORT0 and
	// the node fronts it.
	Ports int `json:"ports"`
	// Health is an optional readiness path (HTTP GET) used by the probe.
	Health string `json:"health,omitempty"`
}
