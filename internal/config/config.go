// Package config loads and validates the taildeploy TOML configuration.
//
// The TOML file is host and operator configuration only: where state lives,
// what the daemon listens on, how it registers nodes, and the host-wide run
// scalars (ports, health) every project inherits. A build or run *command* has
// no host default: it belongs to the project. The project list — the names, clone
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

// Run describes how a release runs. It is an alias for spec.Run. Ports is how
// many consecutive ports to allocate; the first is PORT0 and the node fronts
// it. Health is an optional readiness path. There is no host default for
// Command: a project declares its own run script.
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

	// Defaults holds the computed [defaults.run]: the host-wide run scalars
	// every project inherits, with run.ports=1 already applied. Commands have
	// no host default.
	Defaults struct {
		Run Run
	}
}

// fileConfig mirrors the TOML shape. The defaults use runFile, which
// deliberately omits a command and Env: a build or run command belongs to the
// project, and declared env is a project or request concept, not a host
// default, so declaring either is an unknown key.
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
	Defaults     defaultsFile `toml:"defaults"`
}

// defaultsFile is the `[defaults]` table: the host-wide values every project
// inherits. Only run scalars are host-level, so `[defaults.build]` is an
// unknown key.
type defaultsFile struct {
	Run runFile `toml:"run"`
}

// runFile is the `[defaults.run]` table without a command or Env: a host-wide
// command or env default is not part of the config, so declaring one is
// rejected as an unknown key.
type runFile struct {
	Ports  int    `toml:"ports"`
	Health string `toml:"health"`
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

	// Compute the effective host defaults a project inherits: the run scalars
	// only. The build and run commands live in projects.json and are merged at
	// creation time, not here. run.Ports defaults to 1 when unset (a zero value
	// is indistinguishable from absent, and a block cannot be smaller than one
	// port).
	c.Defaults.Run = Run{Ports: raw.Defaults.Run.Ports, Health: raw.Defaults.Run.Health}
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

	return nil
}
