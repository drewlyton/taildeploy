// Package config loads and validates the taildeploy TOML configuration.
//
// The TOML file is host and operator configuration only: where state lives,
// what the daemon listens on, how it registers nodes, the host-wide run health
// path, and the fixed port block every deployment reserves. A build or run
// *command* has no host default: it belongs to the project. The project list —
// the names, clone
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

// Run describes how a release runs. It is an alias for spec.Run. Health is an
// optional readiness path. There is no host default for Command: a project
// declares its own run script, and the port count is the host's fixed
// PortBlock, not part of Run.
type Run = spec.Run

// DefaultPortBlock is how many consecutive ports every deployment reserves when
// `port_block` is unset: a contiguous block starting at PORT0, the port the node
// fronts. The rest is headroom for an application that opens more than one
// listener, so a user never has to count ports.
const DefaultPortBlock = 16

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

	// PortBlock is how many consecutive loopback ports every deployment
	// reserves. It is host-level, not a project or request field: the block is
	// the same for every deployment, and the user never states a count.
	PortBlock int

	// Defaults holds the computed [defaults.run]: the host-wide run scalars
	// every project inherits. Commands have no host default.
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
	PortBlock    int          `toml:"port_block"`
	Defaults     defaultsFile `toml:"defaults"`
}

// defaultsFile is the `[defaults]` table: the host-wide values every project
// inherits. Only run scalars are host-level, so `[defaults.build]` is an
// unknown key.
type defaultsFile struct {
	Run runFile `toml:"run"`
}

// runFile is the `[defaults.run]` table without a command, a port count, or
// Env: a host-wide command, a per-deployment port count, or an env default is
// not part of the config, so declaring one is rejected as an unknown key.
type runFile struct {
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

	// Compute the effective host defaults a project inherits: the run health
	// path only. The build and run commands live in projects.json and are merged
	// at creation time, not here.
	c.Defaults.Run = Run{Health: raw.Defaults.Run.Health}

	// Every deployment reserves the same contiguous port block. Its size is a
	// host setting, not a project or request one: a user should not have to know
	// how many ports an application opens.
	c.PortBlock = raw.PortBlock
	if c.PortBlock == 0 {
		c.PortBlock = DefaultPortBlock
	}

	if err := c.Validate(); err != nil {
		return nil, err
	}
	return c, nil
}

// PortBlockSize is how many consecutive ports a deployment reserves: the
// configured port_block, or DefaultPortBlock when it is unset. Load always sets
// it, so the fallback only matters for a zero-value Config — a test, or a caller
// that builds one by hand.
func (c *Config) PortBlockSize() int {
	if c.PortBlock <= 0 {
		return DefaultPortBlock
	}
	return c.PortBlock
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
