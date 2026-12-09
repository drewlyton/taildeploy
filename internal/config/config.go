// Package config loads and validates the taildeploy TOML configuration.
//
// The TOML file is host and operator configuration only: where state lives,
// what the daemon listens on, how it registers nodes, and the default build and
// run scripts every project inherits. The project list — the names, clone
// URLs, and per-project overrides a create request resolves against — is daemon
// data, not config, and lives in <state_dir>/projects.json (internal/projects).
//
// Load is strict: an unknown key is an error naming the key, so a leftover
// `[[project]]` table or a removed `output = ...` fails loudly rather than being
// silently ignored.
package config

import (
	"errors"
	"fmt"
	"net"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/BurntSushi/toml"
	"github.com/drewlyton/taildeploy/internal/fsutil"
	"github.com/drewlyton/taildeploy/internal/spec"
)

// Build describes how a project's source becomes a release. It is an alias for
// spec.Build so the config, the deployment record, and the reconciler all speak
// the same shape. Command and Before are argv arrays, never shell strings, so a
// genuine shell must be named explicitly.
type Build = spec.Build

// Run describes how a release runs. It is an alias for spec.Run. Command is an
// argv array, never a shell string. Ports is how many consecutive ports to
// allocate; the first is PORT0 and the node fronts it. Health is an optional
// readiness path.
type Run = spec.Run

// Config is a fully parsed and validated configuration.
type Config struct {
	StateDir    string
	Listen      string
	HTTPPort    int
	UIName      string
	AuthKeyFile string
	Tag         string
	Identity    bool

	PollInterval time.Duration
	MemoryMax    string
	CPUQuota     string
	TasksMax     int
	GC           GCConfig

	// Defaults holds the computed [defaults.build] and [defaults.run], with
	// the scalar defaults (run.ports=1 and friends) already applied.
	Defaults struct {
		Build Build
		Run   Run
	}
}

// GCConfig is the [gc] section: the release garbage collector's schedule and
// the free-space floor a build insists on before it starts.
//
// The collector deletes a release only when no deployment record and no build
// in flight refers to it, so a stopped or failed deployment keeps its release
// for as long as its record exists; nothing here can configure a release away.
type GCConfig struct {
	// Enabled runs the collector at startup and on Interval while serving.
	Enabled bool
	// Interval is how often the collector runs.
	Interval time.Duration
	// MinFree is the free space, in bytes, a build must have before it starts.
	// A build below it fails at once with a clear error rather than dying
	// inside the compiler with "no space left on device".
	MinFree int64
}

// DefaultGCMinFree is the free-space floor a build insists on when [gc] does
// not name one: a monorepo build's scratch and the Go build cache it feeds can
// add a few gigabytes while it runs.
const DefaultGCMinFree = 1 << 30 // 1 GiB

// fileConfig mirrors the TOML shape. The build defaults decode straight into
// spec.Build; the run defaults use runFile, which deliberately omits Env so a
// `[defaults.run] env` table is an unknown key (declared env is a project or
// request concept, not a host default).
type fileConfig struct {
	StateDir     string       `toml:"state_dir"`
	Listen       string       `toml:"listen"`
	HTTPPort     int          `toml:"http_port"`
	UIName       string       `toml:"ui_name"`
	AuthKeyFile  string       `toml:"auth_key_file"`
	Tag          string       `toml:"tag"`
	Identity     bool         `toml:"identity"`
	PollInterval string       `toml:"poll_interval"`
	MemoryMax    string       `toml:"memory_max"`
	CPUQuota     string       `toml:"cpu_quota"`
	TasksMax     int          `toml:"tasks_max"`
	GC           gcFile       `toml:"gc"`
	Defaults     defaultsFile `toml:"defaults"`
}

// gcFile is the raw [gc] table. Enabled is a pointer so an absent key can
// default to true, unlike a false one that was written out.
type gcFile struct {
	Enabled  *bool  `toml:"enabled"`
	Interval string `toml:"interval"`
	MinFree  string `toml:"min_free"`
}

type defaultsFile struct {
	Build spec.Build `toml:"build"`
	Run   runFile    `toml:"run"`
}

// runFile is the `[defaults.run]` table without Env: a host-wide env default
// is not part of the config, so declaring one is rejected as an unknown key.
type runFile struct {
	Command []string `toml:"command"`
	Ports   int      `toml:"ports"`
	Health  string   `toml:"health"`
}

// Load parses path, applies the scalar defaults to the effective
// `[defaults.build]`/`[defaults.run]`, validates the result, and returns it. It
// is pure parse plus validate: nothing is memoised and no external state is
// consulted beyond the file and the paths the file names.
func Load(path string) (*Config, error) {
	var raw fileConfig
	md, err := toml.DecodeFile(path, &raw)
	if err != nil {
		return nil, fmt.Errorf("parse %s: %w", path, err)
	}
	if und := md.Undecoded(); len(und) > 0 {
		keys := make([]string, 0, len(und))
		for _, k := range und {
			keys = append(keys, k.String())
		}
		return nil, fmt.Errorf("parse %s: unknown key(s): %s", path, strings.Join(keys, ", "))
	}

	c := &Config{
		StateDir:    raw.StateDir,
		Listen:      raw.Listen,
		HTTPPort:    raw.HTTPPort,
		UIName:      raw.UIName,
		AuthKeyFile: raw.AuthKeyFile,
		Tag:         raw.Tag,
		Identity:    raw.Identity,
		MemoryMax:   raw.MemoryMax,
		CPUQuota:    raw.CPUQuota,
		TasksMax:    raw.TasksMax,
	}

	// Scalar defaults.
	if c.Listen == "" {
		c.Listen = "127.0.0.1:8080"
	}
	// http_port defaults to the port part of listen, whose own default has
	// just been applied. listen must always parse as host:port: the daemon
	// binds to it even when http_port is set explicitly.
	_, port, err := net.SplitHostPort(c.Listen)
	if err != nil {
		return nil, fmt.Errorf("listen: %q is not host:port: %w", c.Listen, err)
	}
	if c.HTTPPort == 0 {
		p, err := strconv.Atoi(port)
		if err != nil {
			return nil, fmt.Errorf("listen: %q: port %q is not numeric: %w", c.Listen, port, err)
		}
		c.HTTPPort = p
	}

	if c.UIName == "" {
		c.UIName = "taildeploy"
	}
	if c.MemoryMax == "" {
		c.MemoryMax = "2G"
	}
	if c.CPUQuota == "" {
		c.CPUQuota = "100%"
	}
	if c.TasksMax == 0 {
		c.TasksMax = 256
	}

	c.PollInterval = 30 * time.Second
	if raw.PollInterval != "" {
		d, err := time.ParseDuration(raw.PollInterval)
		if err != nil {
			return nil, fmt.Errorf("poll_interval: invalid duration %q: %w", raw.PollInterval, err)
		}
		c.PollInterval = d
	}

	c.GC = GCConfig{Enabled: true, Interval: time.Hour, MinFree: DefaultGCMinFree}
	if raw.GC.Enabled != nil {
		c.GC.Enabled = *raw.GC.Enabled
	}
	if raw.GC.Interval != "" {
		d, err := time.ParseDuration(raw.GC.Interval)
		if err != nil {
			return nil, fmt.Errorf("gc.interval: invalid duration %q: %w", raw.GC.Interval, err)
		}
		c.GC.Interval = d
	}
	if raw.GC.MinFree != "" {
		n, err := ParseBytes(raw.GC.MinFree)
		if err != nil {
			return nil, fmt.Errorf("gc.min_free: %w", err)
		}
		c.GC.MinFree = n
	}

	// Compute the effective defaults a project inherits. Per-project overrides
	// live in projects.json and are merged at creation time, not here. run.Ports
	// defaults to 1 when unset (a zero value is indistinguishable from absent,
	// and a block cannot be smaller than one port).
	c.Defaults.Build = raw.Defaults.Build
	c.Defaults.Run = Run{Command: raw.Defaults.Run.Command, Ports: raw.Defaults.Run.Ports, Health: raw.Defaults.Run.Health}
	if c.Defaults.Run.Ports == 0 {
		c.Defaults.Run.Ports = 1
	}

	if err := c.Validate(); err != nil {
		return nil, err
	}
	return c, nil
}

// Validate checks every pure rule in the config reference. It returns the first
// violation, named by the offending key, so a daemon never half-starts.
func (c *Config) Validate() error {
	if c.StateDir == "" {
		return errors.New("state_dir: is required")
	}
	if err := fsutil.WritableDir(c.StateDir); err != nil {
		return fmt.Errorf("state_dir: %v", err)
	}

	if c.AuthKeyFile == "" {
		return errors.New("auth_key_file: is required")
	}
	info, err := os.Stat(c.AuthKeyFile)
	if err != nil {
		return fmt.Errorf("auth_key_file: %s: %w", c.AuthKeyFile, err)
	}
	if info.Mode().Perm() != 0o600 {
		return fmt.Errorf("auth_key_file: %s: mode %o, want 0600", c.AuthKeyFile, info.Mode().Perm())
	}

	if c.GC.Interval <= 0 {
		return errors.New("gc.interval: must be positive")
	}
	if c.GC.MinFree < 0 {
		return errors.New("gc.min_free: must not be negative")
	}

	return nil
}

// ParseBytes parses a byte size: a bare integer is bytes, and a suffix of
// KiB/MiB/GiB/TiB (1024-based) or KB/MB/GB/TB (1000-based) scales it. It is the
// form [gc] min_free takes.
func ParseBytes(s string) (int64, error) {
	raw := strings.TrimSpace(s)
	if raw == "" {
		return 0, errors.New("empty size")
	}
	upper := strings.ToUpper(raw)
	units := []struct {
		suffix string
		scale  int64
	}{
		{"KIB", 1 << 10}, {"MIB", 1 << 20}, {"GIB", 1 << 30}, {"TIB", 1 << 40},
		{"KB", 1000}, {"MB", 1000 * 1000}, {"GB", 1000 * 1000 * 1000}, {"TB", 1000 * 1000 * 1000 * 1000},
		{"B", 1},
	}
	scale := int64(1)
	for _, u := range units {
		if strings.HasSuffix(upper, u.suffix) {
			scale = u.scale
			upper = strings.TrimSpace(strings.TrimSuffix(upper, u.suffix))
			break
		}
	}
	n, err := strconv.ParseInt(upper, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("invalid size %q", s)
	}
	if n < 0 {
		return 0, fmt.Errorf("invalid size %q: must not be negative", s)
	}
	return n * scale, nil
}
