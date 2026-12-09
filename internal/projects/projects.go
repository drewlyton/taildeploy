// Package projects persists the operator's project list.
//
// A project is a name, a clone URL (its source), and the build and run that
// make that source deployable. The list lives in one JSON file,
// <state_dir>/projects.json, owned
// by the daemon: the TOML config carries host settings only. A project is added,
// replaced, or removed by the CLI (`taildeploy project add|ls|rm`) and by the
// daemon's own API (`POST`/`PUT`/`DELETE /api/projects`), which is what lets a
// UI manage the list. The daemon reads it at deployment-creation time, and never
// caches it: every read hits the file, so a write is visible to the next create.
//
// Writes are atomic — a temp file in the same directory, fsynced, renamed over
// the destination, and the directory fsynced — and serialized by a process
// mutex plus an advisory lock on <dir>/.lock, exactly as internal/store does,
// so the CLI, the API, and a running daemon can write the same file safely.
// Readers never see a torn file: they see the old bytes or the new bytes.
package projects

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/drewlyton/taildeploy/internal/fsutil"
	"github.com/drewlyton/taildeploy/internal/lockfile"
	"github.com/drewlyton/taildeploy/internal/spec"
)

// ErrNotFound is returned when a name has no entry in projects.json.
var ErrNotFound = errors.New("project not found")

// ErrExists is returned by Add when the name is already present.
var ErrExists = errors.New("project already exists")

// ErrInvalid is returned by Add and Update for an entry that cannot be stored:
// a missing or unusable name, or a missing URL. It wraps the specific reason.
var ErrInvalid = errors.New("invalid project")

// Project is one entry in projects.json.
//
// URL is the clone URL (the project's source). Build describes how the source
// becomes a release and is optional: a project with no build command has no
// build step. Run describes how the release runs and must carry a command for
// the project to be deployable — there is no host default, and the API refuses
// a project without one. A create request may override either in turn.
//
// Ephemeral, Temporary, and TTLDays are the lifecycle defaults a deployment
// created from this project inherits, layered under the create request. A nil
// pointer means the constant: ephemeral true, temporary false. TTLDays is the
// lifetime in days, 0 meaning the constant (7) when the effective temporary is
// true, and it is ignored when it is false.
type Project struct {
	Name  string      `json:"name"`
	URL   string      `json:"url"`
	Build *spec.Build `json:"build,omitempty"`
	Run   *spec.Run   `json:"run,omitempty"`

	Ephemeral *bool `json:"ephemeral,omitempty"`
	Temporary *bool `json:"temporary,omitempty"`
	TTLDays   int   `json:"ttl_days,omitempty"`
}

// Validate checks that an entry is identifiable and clonable, and that its
// declared lifetime is not negative.
func (r Project) Validate() error {
	if r.Name == "" {
		return fmt.Errorf("%w: name is required", ErrInvalid)
	}
	if r.Name == "." || r.Name == ".." || strings.ContainsAny(r.Name, "/\\") {
		return fmt.Errorf("%w: invalid name %q", ErrInvalid, r.Name)
	}
	if r.URL == "" {
		return fmt.Errorf("%w: %s: url is required", ErrInvalid, r.Name)
	}
	if r.TTLDays < 0 {
		return fmt.Errorf("%w: %s: ttl_days must not be negative", ErrInvalid, r.Name)
	}
	return nil
}

// EffectiveBuild returns the project's build. There is no host default, so a
// project that declares none has none: a checkout with no build command still
// "builds".
func (r Project) EffectiveBuild() spec.Build {
	if r.Build == nil {
		return spec.Build{}
	}
	return *r.Build
}

// EffectiveRun layers the project's run over the host's run scalars.
// [defaults.run] supplies only the port count and health path, so the base's
// command is never set; the project's or a create request's is the only source.
// env is merged key by key: the project's entries win over the default's, and
// an undeclared key is inherited.
func (r Project) EffectiveRun(base spec.Run) spec.Run {
	if r.Run == nil {
		return base
	}
	return spec.MergeRun(base, *r.Run)
}

// Store reads and writes projects.json under a directory. The zero value is not
// usable; obtain one with Open.
type Store struct {
	dir string // <state_dir>; projects.json and .lock live here

	// mu serializes writes within this process. The lockfile on <dir>/.lock
	// does the same across processes.
	mu sync.Mutex
}

const (
	fileName       = "projects.json"
	legacyFileName = "repos.json"
	lockName       = ".lock"
)

// fileJSON is the on-disk shape. The wrapper makes the file self-describing and
// leaves room for a version key later.
type fileJSON struct {
	Projects []Project `json:"projects"`
}

// Open opens (creating the directory if necessary) a project list rooted at dir,
// the daemon's state directory. It reads the file to fail early on a malformed
// one; a missing file is an empty list, not an error.
//
// A legacy repos.json in the directory is a hard error, not an ignored file.
// Pre-rename state is not migrated — there is no compatibility read — so a stale
// file would otherwise present an empty project list while the old deployment
// records stayed: a silent half-working instance. Fail loudly with the one fix,
// as config.Load does for an unknown key.
func Open(dir string) (*Store, error) {
	if err := fsutil.MkdirAll(dir, 0o755); err != nil {
		return nil, fmt.Errorf("projects: create %s: %w", dir, err)
	}
	if _, err := os.Stat(filepath.Join(dir, legacyFileName)); err == nil {
		return nil, fmt.Errorf("projects: %s present: this is pre-rename state and is not migrated; delete the state directory and recreate", legacyFileName)
	}
	s := &Store{dir: dir}
	if _, err := s.read(); err != nil {
		return nil, err
	}
	return s, nil
}

// List returns every entry in file order. The slice is never nil.
func (s *Store) List() ([]Project, error) {
	return s.read()
}

// Get returns the project named name and whether it exists.
func (s *Store) Get(name string) (Project, bool) {
	list, err := s.read()
	if err != nil {
		return Project{}, false
	}
	for _, r := range list {
		if r.Name == name {
			return r, true
		}
	}
	return Project{}, false
}

// Add appends a project. It refuses a duplicate name and an invalid entry.
func (s *Store) Add(r Project) error {
	if err := r.Validate(); err != nil {
		return err
	}
	return s.mutate(func(list []Project) ([]Project, error) {
		for _, e := range list {
			if e.Name == r.Name {
				return nil, fmt.Errorf("projects: %q: %w", r.Name, ErrExists)
			}
		}
		return append(list, r), nil
	})
}

// Update replaces the entry named r.Name in place, preserving its position in
// the file, and refuses an invalid entry. It is the whole-entry write behind
// PUT: an entry's build and run are replaced, not merged, so an omitted field is
// cleared — there is no host default to inherit it back. A missing name is
// ErrNotFound.
func (s *Store) Update(r Project) error {
	if err := r.Validate(); err != nil {
		return err
	}
	return s.mutate(func(list []Project) ([]Project, error) {
		// mutate hands us a slice read from disk; copy so a caller's retained
		// slice never aliases what we write.
		out := make([]Project, len(list))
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
			return nil, fmt.Errorf("projects: %q: %w", r.Name, ErrNotFound)
		}
		return out, nil
	})
}

// Remove deletes the project named name. A missing name is ErrNotFound.
func (s *Store) Remove(name string) error {
	return s.mutate(func(list []Project) ([]Project, error) {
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
			return nil, fmt.Errorf("projects: %q: %w", name, ErrNotFound)
		}
		return out, nil
	})
}

// mutate runs a read-modify-write cycle under both the process mutex and the
// advisory lock, so two processes (a CLI invocation and a running daemon) can
// never lose an update.
func (s *Store) mutate(fn func([]Project) ([]Project, error)) error {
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
		next = []Project{}
	}
	return s.write(next)
}

// read loads projects.json. A missing file is an empty list.
func (s *Store) read() ([]Project, error) {
	data, err := os.ReadFile(filepath.Join(s.dir, fileName))
	if err != nil {
		if os.IsNotExist(err) {
			return []Project{}, nil
		}
		return nil, fmt.Errorf("projects: read %s: %w", fileName, err)
	}
	var f fileJSON
	if err := json.Unmarshal(data, &f); err != nil {
		return nil, fmt.Errorf("projects: decode %s: %w", fileName, err)
	}
	if f.Projects == nil {
		return []Project{}, nil
	}
	return f.Projects, nil
}

// write marshals list and writes projects.json atomically.
func (s *Store) write(list []Project) error {
	if list == nil {
		list = []Project{}
	}
	data, err := json.MarshalIndent(fileJSON{Projects: list}, "", "  ")
	if err != nil {
		return fmt.Errorf("projects: encode: %w", err)
	}
	data = append(data, '\n')
	if err := fsutil.WriteFileAtomic(filepath.Join(s.dir, fileName), data); err != nil {
		return fmt.Errorf("projects: write %s: %w", fileName, err)
	}
	return nil
}
