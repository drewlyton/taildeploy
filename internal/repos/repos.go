// Package repos persists the operator's repository list.
//
// A repository is a name, a clone URL, and optional build/run overrides. The
// list lives in one JSON file, <state_dir>/repos.json, owned by the daemon: the
// TOML config carries host settings only, and a repo is added, listed, or
// written by the CLI (`tailsite repo add|ls|rm`) and by the daemon's own API
// (`POST`/`PUT`/`DELETE /api/repos`), which is what lets a UI manage the list.
// The daemon reads it at deployment-creation time, and never caches it: every
// read hits the file, so a write is visible to the next create.
//
// Writes are atomic — a temp file in the same directory, fsynced, renamed over
// the destination, and the directory fsynced — and serialized by a process
// mutex plus an advisory lock on <dir>/.lock, exactly as internal/store does,
// so the CLI, the API, and a running daemon can write the same file safely.
// Readers never see a torn file: they see the old bytes or the new bytes.
package repos

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/drewlyton/tailsite/internal/fsutil"
	"github.com/drewlyton/tailsite/internal/lockfile"
	"github.com/drewlyton/tailsite/internal/spec"
)

// ErrNotFound is returned when a name has no entry in repos.json.
var ErrNotFound = errors.New("repo not found")

// ErrExists is returned by Add when the name is already present.
var ErrExists = errors.New("repo already exists")

// ErrInvalid is returned by Add and Update for an entry that cannot be stored:
// a missing or unusable name, or a missing URL. It wraps the specific reason.
var ErrInvalid = errors.New("invalid repo")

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
		return fmt.Errorf("%w: name is required", ErrInvalid)
	}
	if r.Name == "." || r.Name == ".." || strings.ContainsAny(r.Name, "/\\") {
		return fmt.Errorf("%w: invalid name %q", ErrInvalid, r.Name)
	}
	if r.URL == "" {
		return fmt.Errorf("%w: %s: url is required", ErrInvalid, r.Name)
	}
	return nil
}

// EffectiveBuild layers the repo's build overrides onto a host default.
func (r Repo) EffectiveBuild(base spec.Build) spec.Build {
	if r.Build == nil {
		return base
	}
	return spec.MergeBuild(base, *r.Build)
}

// EffectiveRun layers the repo's run overrides onto a host default. env is
// merged key by key: the repo's entries win over the default's, and an
// undeclared key is inherited.
func (r Repo) EffectiveRun(base spec.Run) spec.Run {
	if r.Run == nil {
		return base
	}
	return spec.MergeRun(base, *r.Run)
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

// Update replaces the entry named r.Name in place, preserving its position in
// the file, and refuses an invalid entry. It is the whole-entry write behind
// PUT: an entry's build/run overrides are replaced, not merged, so omitted
// fields inherit the host default exactly as they do for a repo that never
// declared them. A missing name is ErrNotFound.
func (s *Store) Update(r Repo) error {
	if err := r.Validate(); err != nil {
		return err
	}
	return s.mutate(func(list []Repo) ([]Repo, error) {
		// mutate hands us a slice read from disk; copy so a caller's retained
		// slice never aliases what we write.
		out := make([]Repo, len(list))
		copy(out, list)
		found := false
		for i := range out {
			if out[i].Name == r.Name {
				out[i] = r
				found = true
				break
			}
		}
		if !found {
			return nil, fmt.Errorf("repos: %q: %w", r.Name, ErrNotFound)
		}
		return out, nil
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
	if err := fsutil.WriteFileAtomic(filepath.Join(s.dir, fileName), data); err != nil {
		return fmt.Errorf("repos: write %s: %w", fileName, err)
	}
	return nil
}
