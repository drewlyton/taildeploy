// Package repos persists the operator's repository list.
//
// A repository is a name, a clone URL, and optional build/run overrides. The
// list lives in one JSON file, <state_dir>/repos.json, owned by the daemon: the
// TOML config carries host settings only, and a repo is added, listed, or
// removed through the CLI (`taildeploy repo add|ls|rm`). The daemon reads it at
// deployment-creation time.
//
// Writes are atomic — a temp file in the same directory, fsynced, renamed over
// the destination, and the directory fsynced — and serialized by a process
// mutex plus an advisory lock on <dir>/.lock, exactly as internal/store does,
// so the CLI and a running daemon can write the same file safely. Readers never
// see a torn file: they see the old bytes or the new bytes.
package repos

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/drewlyton/taildeploy/internal/lockfile"
	"github.com/drewlyton/taildeploy/internal/spec"
)

// ErrNotFound is returned when a name has no entry in repos.json.
var ErrNotFound = errors.New("repo not found")

// ErrExists is returned by Add when the name is already present.
var ErrExists = errors.New("repo already exists")

// Repo is one entry in repos.json.
//
// URL is the clone URL. Build and Run are optional overrides for the host's
// [defaults.build]/[defaults.run]; a field left unset inherits the default, and
// a create request may override either in turn.
type Repo struct {
	Name  string      `json:"name"`
	URL   string      `json:"url"`
	Build *spec.Build `json:"build,omitempty"`
	Run   *spec.Run   `json:"run,omitempty"`
}

// Validate checks that an entry is identifiable and clonable.
func (r Repo) Validate() error {
	if r.Name == "" {
		return errors.New("repos: name is required")
	}
	if r.Name == "." || r.Name == ".." || strings.ContainsAny(r.Name, "/\\") {
		return fmt.Errorf("repos: invalid name %q", r.Name)
	}
	if r.URL == "" {
		return fmt.Errorf("repos: %s: url is required", r.Name)
	}
	return nil
}

// EffectiveBuild layers the repo's build overrides onto a host default.
func (r Repo) EffectiveBuild(base spec.Build) spec.Build {
	if r.Build == nil {
		return base
	}
	if r.Build.Command != nil {
		base.Command = r.Build.Command
	}
	if r.Build.Before != nil {
		base.Before = r.Build.Before
	}
	return base
}

// EffectiveRun layers the repo's run overrides onto a host default. env is
// merged key by key: the repo's entries win over the default's, and an
// undeclared key is inherited.
func (r Repo) EffectiveRun(base spec.Run) spec.Run {
	if r.Run == nil {
		return base
	}
	if r.Run.Command != nil {
		base.Command = r.Run.Command
	}
	if r.Run.Ports != 0 {
		base.Ports = r.Run.Ports
	}
	if r.Run.Health != "" {
		base.Health = r.Run.Health
	}
	base.Env = spec.MergeEnv(base.Env, r.Run.Env)
	return base
}

// Store reads and writes repos.json under a directory. The zero value is not
// usable; obtain one with Open.
type Store struct {
	dir string // <state_dir>; repos.json and .lock live here

	// mu serializes writes within this process. The lockfile on <dir>/.lock
	// does the same across processes.
	mu sync.Mutex
}

const (
	fileName = "repos.json"
	lockName = ".lock"
)

// fileJSON is the on-disk shape. The wrapper makes the file self-describing and
// leaves room for a version key later.
type fileJSON struct {
	Repos []Repo `json:"repos"`
}

// Open opens (creating the directory if necessary) a repo list rooted at dir,
// the daemon's state directory. It reads the file to fail early on a malformed
// one; a missing file is an empty list, not an error.
func Open(dir string) (*Store, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, fmt.Errorf("repos: create %s: %w", dir, err)
	}
	s := &Store{dir: dir}
	if _, err := s.read(); err != nil {
		return nil, err
	}
	return s, nil
}

// List returns every entry in file order. The slice is never nil.
func (s *Store) List() ([]Repo, error) {
	return s.read()
}

// Get returns the repo named name and whether it exists.
func (s *Store) Get(name string) (Repo, bool) {
	list, err := s.read()
	if err != nil {
		return Repo{}, false
	}
	for _, r := range list {
		if r.Name == name {
			return r, true
		}
	}
	return Repo{}, false
}

// Add appends a repo. It refuses a duplicate name and an invalid entry.
func (s *Store) Add(r Repo) error {
	if err := r.Validate(); err != nil {
		return err
	}
	return s.mutate(func(list []Repo) ([]Repo, error) {
		for _, e := range list {
			if e.Name == r.Name {
				return nil, fmt.Errorf("repos: %q: %w", r.Name, ErrExists)
			}
		}
		return append(list, r), nil
	})
}

// Remove deletes the repo named name. A missing name is ErrNotFound.
func (s *Store) Remove(name string) error {
	return s.mutate(func(list []Repo) ([]Repo, error) {
		out := list[:0]
		found := false
		for _, r := range list {
			if r.Name == name {
				found = true
				continue
			}
			out = append(out, r)
		}
		if !found {
			return nil, fmt.Errorf("repos: %q: %w", name, ErrNotFound)
		}
		return out, nil
	})
}

// mutate runs a read-modify-write cycle under both the process mutex and the
// advisory lock, so two processes (a CLI invocation and a running daemon) can
// never lose an update.
func (s *Store) mutate(fn func([]Repo) ([]Repo, error)) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	release, err := lockfile.Acquire(filepath.Join(s.dir, lockName))
	if err != nil {
		return err
	}
	defer release()

	list, err := s.read()
	if err != nil {
		return err
	}
	next, err := fn(list)
	if err != nil {
		return err
	}
	if next == nil {
		next = []Repo{}
	}
	return s.write(next)
}

// read loads repos.json. A missing file is an empty list.
func (s *Store) read() ([]Repo, error) {
	data, err := os.ReadFile(filepath.Join(s.dir, fileName))
	if err != nil {
		if os.IsNotExist(err) {
			return []Repo{}, nil
		}
		return nil, fmt.Errorf("repos: read %s: %w", fileName, err)
	}
	var f fileJSON
	if err := json.Unmarshal(data, &f); err != nil {
		return nil, fmt.Errorf("repos: decode %s: %w", fileName, err)
	}
	if f.Repos == nil {
		return []Repo{}, nil
	}
	return f.Repos, nil
}

// write marshals list and writes repos.json atomically.
func (s *Store) write(list []Repo) error {
	if list == nil {
		list = []Repo{}
	}
	data, err := json.MarshalIndent(fileJSON{Repos: list}, "", "  ")
	if err != nil {
		return fmt.Errorf("repos: encode: %w", err)
	}
	data = append(data, '\n')
	if err := writeFileAtomic(s.dir, fileName, data); err != nil {
		return fmt.Errorf("repos: write %s: %w", fileName, err)
	}
	return nil
}

// writeFileAtomic writes data to base within dir via a temp file in the same
// directory, fsyncs the file, renames it over base, and fsyncs the directory so
// the rename is durable. It mirrors internal/store's writer.
func writeFileAtomic(dir, base string, data []byte) error {
	tmp, err := os.CreateTemp(dir, "."+base+"-*.tmp")
	if err != nil {
		return fmt.Errorf("temp file in %s: %w", dir, err)
	}
	name := tmp.Name()
	remove := func() {
		tmp.Close()
		os.Remove(name)
	}

	if _, err := tmp.Write(data); err != nil {
		remove()
		return fmt.Errorf("write %s: %w", name, err)
	}
	if err := tmp.Sync(); err != nil {
		remove()
		return fmt.Errorf("fsync %s: %w", name, err)
	}
	if err := tmp.Close(); err != nil {
		os.Remove(name)
		return fmt.Errorf("close %s: %w", name, err)
	}
	if err := os.Rename(name, filepath.Join(dir, base)); err != nil {
		os.Remove(name)
		return fmt.Errorf("rename over %s: %w", base, err)
	}

	d, err := os.Open(dir)
	if err != nil {
		return fmt.Errorf("open dir %s: %w", dir, err)
	}
	defer d.Close()
	if err := d.Sync(); err != nil {
		return fmt.Errorf("fsync dir %s: %w", dir, err)
	}
	return nil
}
