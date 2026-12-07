// Package config loads and validates the taildeploy TOML configuration.
//
// The config file is the one place operator intent is written down, so this
// package does two things that look small but are load-bearing: it resolves
// the three-layer override structure (top-level defaults, per-repo, then
// per-service) into the effective settings the reconciler consumes, and it
// refuses to hand back a config that would half-start.
//
// Kind is never declared in the file. It is derived from what a deployment
// actually does — a run command, a build artifact, or an adopted port — so a
// config cannot claim a kind it fails to back up. The derivation lives here,
// not in the reconciler, because every package below the reconciler must not
// need to know about config shape; they receive plain kinds and settings.
package config

import (
	"errors"
	"fmt"
	"net"
	"os"
	"strconv"
	"time"

	"github.com/BurntSushi/toml"
	"github.com/drewlyton/taildeploy/internal/naming"
)

// Kind is the derived class of a deployment. It is one of three values and is
// never user-declared; it follows from run.command, build.output, or port.
type Kind string

const (
	KindProcess  Kind = "process"
	KindStatic   Kind = "static"
	KindExternal Kind = "external"
)

// Build describes how a repository becomes a release. Command and Before are
// argv arrays, never shell strings, so a genuine shell must be named
// explicitly. Output, when non-empty, marks the subdirectory of the checkout
// that is served and makes a deployment `static` by default.
type Build struct {
	Command []string
	Before  []string
	Output  string
}

// Run describes how a release runs. Command is an argv array, never a shell
// string. Ports is how many consecutive ports to allocate; the first is PORT0
// and the node fronts it. Health is an optional readiness path.
type Run struct {
	Command []string
	Ports   int
	Health  string
}

// Repo is one allowlisted repository with its effective build/run after the
// top-level defaults have been applied and any per-repo overrides merged in.
type Repo struct {
	Name    string
	URL     string
	Build   Build
	Run     Run
	EnvFile string
}

// Service is one declared deployment. Its Build and Run are the effective
// settings after defaults, its repository's overrides, and its own overrides
// have been merged in the fixed order.
type Service struct {
	Name    string
	Repo    string
	Ref     string
	Port    int
	Build   Build
	Run     Run
	EnvFile string

	// resolved records that Load has already merged the repo's overrides and
	// the service's own overrides into Build and Run. It is what lets Kind tell
	// a value the config deliberately cancelled (run.command = [],
	// build.output = "") apart from one that was never set, without
	// re-resolving the repo and resurrecting the cancelled value.
	resolved bool
}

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

	// Defaults holds the computed [defaults.build] and [defaults.run], with
	// the scalar defaults (run.ports=1 and friends) already applied.
	Defaults struct {
		Build Build
		Run   Run
	}

	Repos    []Repo
	Services []Service
}

// fileConfig mirrors the TOML shape. Override layers use pointer fields so an
// explicitly empty value (e.g. output = "" to cancel a default) is
// distinguishable from a key that was not written at all. That distinction is
// the whole point of the override mechanism.
type fileConfig struct {
	StateDir     string        `toml:"state_dir"`
	Listen       string        `toml:"listen"`
	HTTPPort     int           `toml:"http_port"`
	UIName       string        `toml:"ui_name"`
	AuthKeyFile  string        `toml:"auth_key_file"`
	Tag          string        `toml:"tag"`
	Identity     bool          `toml:"identity"`
	PollInterval string        `toml:"poll_interval"`
	MemoryMax    string        `toml:"memory_max"`
	CPUQuota     string        `toml:"cpu_quota"`
	TasksMax     int           `toml:"tasks_max"`
	Defaults     defaultsFile  `toml:"defaults"`
	Repo         []repoFile    `toml:"repo"`
	Service      []serviceFile `toml:"service"`
}

type defaultsFile struct {
	Build buildFile `toml:"build"`
	Run   runFile   `toml:"run"`
}

type buildFile struct {
	Command *[]string `toml:"command"`
	Before  *[]string `toml:"before"`
	Output  *string   `toml:"output"`
}

type runFile struct {
	Command *[]string `toml:"command"`
	Ports   *int      `toml:"ports"`
	Health  *string   `toml:"health"`
}

type repoFile struct {
	Name    string    `toml:"name"`
	URL     string    `toml:"url"`
	EnvFile string    `toml:"env_file"`
	Build   buildFile `toml:"build"`
	Run     runFile   `toml:"run"`
}

type serviceFile struct {
	Name    string    `toml:"name"`
	Repo    string    `toml:"repo"`
	Ref     string    `toml:"ref"`
	Port    int       `toml:"port"`
	EnvFile string    `toml:"env_file"`
	Build   buildFile `toml:"build"`
	Run     runFile   `toml:"run"`
}

// Load parses path, applies defaults and the override layers, validates the
// result, and returns it. It is pure parse plus validate: nothing is memoised
// and no external state is consulted beyond the file and the paths the file
// names.
func Load(path string) (*Config, error) {
	var raw fileConfig
	if _, err := toml.DecodeFile(path, &raw); err != nil {
		return nil, fmt.Errorf("parse %s: %w", path, err)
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

	// Compute the effective defaults, then layer them under each repo.
	c.Defaults.Build = mergeBuildFile(Build{}, raw.Defaults.Build)
	c.Defaults.Run = mergeRunFile(Run{}, raw.Defaults.Run)
	if raw.Defaults.Run.Ports == nil {
		c.Defaults.Run.Ports = 1
	}

	byName := make(map[string]Repo, len(raw.Repo))
	for _, r := range raw.Repo {
		repo := Repo{
			Name:    r.Name,
			URL:     r.URL,
			EnvFile: r.EnvFile,
			Build:   mergeBuildFile(c.Defaults.Build, r.Build),
			Run:     mergeRunFile(c.Defaults.Run, r.Run),
		}
		c.Repos = append(c.Repos, repo)
		byName[r.Name] = repo
	}

	// Each service resolves its repo (which already has defaults merged in),
	// then its own overrides. Defaults reach a service only through its repo:
	// an adopted-port service has no repo and therefore no build or run at all.
	for _, s := range raw.Service {
		svc := Service{
			Name:    s.Name,
			Repo:    s.Repo,
			Ref:     s.Ref,
			Port:    s.Port,
			EnvFile: s.EnvFile,
		}
		if s.Repo != "" {
			if repo, ok := byName[s.Repo]; ok {
				svc.Build, svc.Run = repo.Build, repo.Run
				if svc.EnvFile == "" {
					svc.EnvFile = repo.EnvFile
				}
			}
		}
		svc.Build = mergeBuildFile(svc.Build, s.Build)
		svc.Run = mergeRunFile(svc.Run, s.Run)
		svc.resolved = true
		c.Services = append(c.Services, svc)
	}

	if err := c.Validate(); err != nil {
		return nil, err
	}
	return c, nil
}

// Repo returns the repo named name and whether it exists.
func (c *Config) Repo(name string) (Repo, bool) {
	for _, r := range c.Repos {
		if r.Name == name {
			return r, true
		}
	}
	return Repo{}, false
}

// Kind derives the kind of a repo from its already overridden build/run. A
// repo has no port, so a repo that sets neither run.command nor build.output is
// invalid.
func (r Repo) Kind() (Kind, error) {
	return deriveKind(r.Build, r.Run, 0, fmt.Sprintf("repo %q", r.Name))
}

// Kind derives the kind of a service. A service returned by Load is already
// resolved — its Build and Run hold the default, repo, and service overrides
// merged in the fixed order — so this reads those fields as they are. A
// service that did not come from Load (a preview assembled from an API request)
// carries only its own overrides, so its repo is resolved here first.
//
// Deriving from the resolved fields is what makes cancellation meaningful: a
// re-merge would resurrect run.command = [] or build.output = "", because the
// public Build and Run structs can represent a set field but not a cancelled
// one.
func (s Service) Kind(c *Config) (Kind, error) {
	if s.resolved {
		return deriveKind(s.Build, s.Run, s.Port, fmt.Sprintf("service %q", s.Name))
	}

	var b Build
	var run Run
	if s.Repo != "" {
		if repo, ok := c.Repo(s.Repo); ok {
			b, run = repo.Build, repo.Run
		}
	}
	b = mergeBuild(b, s.Build)
	run = mergeRun(run, s.Run)
	return deriveKind(b, run, s.Port, fmt.Sprintf("service %q", s.Name))
}

// Validate checks every pure rule in the config reference. It returns the first
// violation, named by the offending key, so a daemon never half-starts.
func (c *Config) Validate() error {
	if c.StateDir == "" {
		return errors.New("state_dir: is required")
	}
	if err := ensureWritableDir(c.StateDir); err != nil {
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

	seen := make(map[string]bool, len(c.Services))
	for _, s := range c.Services {
		if s.Name == "" {
			return errors.New("service.name: is required")
		}
		if s.Name == "ui" {
			return errors.New(`service.name: "ui" is reserved for the daemon's own node`)
		}
		if seen[s.Name] {
			return fmt.Errorf("service.name: %q is duplicated", s.Name)
		}
		seen[s.Name] = true
		if naming.Slug(s.Name) != s.Name {
			return fmt.Errorf("service.name: %q is not a clean label (it must equal its sanitised form %q), because the node name and systemd unit name are derived from it verbatim", s.Name, naming.Slug(s.Name))
		}
		if s.Repo != "" {
			if _, ok := c.Repo(s.Repo); !ok {
				return fmt.Errorf("service.repo: service %q references undefined repo %q", s.Name, s.Repo)
			}
		}
		if _, err := s.Kind(c); err != nil {
			return err
		}
	}
	return nil
}

// deriveKind applies the derivation rules in order, first match wins.
func deriveKind(b Build, r Run, port int, subject string) (Kind, error) {
	switch {
	case len(r.Command) > 0:
		return KindProcess, nil
	case b.Output != "":
		return KindStatic, nil
	case port > 0:
		return KindExternal, nil
	default:
		return "", fmt.Errorf("%s: cannot derive kind: run.command is empty, build.output is empty, and no port is set", subject)
	}
}

// mergeBuildFile layers an override table onto a base, honouring pointer
// presence so an explicitly empty value can cancel an inherited one.
func mergeBuildFile(base Build, over buildFile) Build {
	if over.Command != nil {
		base.Command = *over.Command
	}
	if over.Before != nil {
		base.Before = *over.Before
	}
	if over.Output != nil {
		base.Output = *over.Output
	}
	return base
}

func mergeRunFile(base Run, over runFile) Run {
	if over.Command != nil {
		base.Command = *over.Command
	}
	if over.Ports != nil {
		base.Ports = *over.Ports
	}
	if over.Health != nil {
		base.Health = *over.Health
	}
	return base
}

// mergeBuild and mergeRun layer an override onto a base for the already-typed
// public structs, where an unset field is the zero value. They are used only by
// Service.Kind on a service that did not come from Load — a raw service has no
// presence information, so an empty field can only mean "not set". A resolved
// service is never re-merged, precisely because that distinction would be lost.
func mergeBuild(base, over Build) Build {
	if len(over.Command) > 0 {
		base.Command = over.Command
	}
	if len(over.Before) > 0 {
		base.Before = over.Before
	}
	if over.Output != "" {
		base.Output = over.Output
	}
	return base
}

func mergeRun(base, over Run) Run {
	if len(over.Command) > 0 {
		base.Command = over.Command
	}
	if over.Ports != 0 {
		base.Ports = over.Ports
	}
	if over.Health != "" {
		base.Health = over.Health
	}
	return base
}

// ensureWritableDir creates dir if needed and proves it is writable by writing
// and removing a temporary file. Creating then testing matters because a
// directory may exist without write permission, and a missing one may exist
// somewhere whose parent refuses to give it to us.
func ensureWritableDir(dir string) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("cannot create %s: %w", dir, err)
	}
	f, err := os.CreateTemp(dir, ".taildeploy-writecheck-*")
	if err != nil {
		return fmt.Errorf("%s is not writable: %w", dir, err)
	}
	name := f.Name()
	if err := f.Close(); err != nil {
		_ = os.Remove(name)
		return fmt.Errorf("%s is not writable: %w", dir, err)
	}
	_ = os.Remove(name)
	return nil
}
