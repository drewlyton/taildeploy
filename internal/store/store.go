// Package store persists deployment records as one JSON file per deployment.
//
// A deployment record is the source of truth for what a reconciler knows about
// one deployment: where its code came from, what commit is built, what state it
// is in, and the URL and port block learned along the way. Records live at
// <dir>/<name>/deployment.json under the daemon's state directory, where dir is
// <state_dir>/deployments.
//
// Writes are atomic and durable: the record is marshalled to a temp file in the
// same directory, fsynced, renamed over the destination, and the directory is
// fsynced so the rename itself survives a crash. Readers therefore never see a
// torn record — they see the old bytes or the new bytes.
//
// Update is the one read-modify-write operation, so it is serialized both by a
// process mutex and by an advisory lock on <dir>/.lock (see internal/lockfile),
// and it re-reads the record under the lock before applying the caller's
// mutation. This is what lets two `up`/`down` invocations race safely: a value
// written between a caller's Get and its Update is merged, not clobbered.
//
// The terminal states failed and stopped are authoritative. Once a record is
// terminal, Update refuses to move it back to a non-terminal state unless the
// caller passes force, so a concurrent stop cannot be reversed by an in-flight
// build finishing later.
package store

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/drewlyton/taildeploy/internal/fsutil"
	"github.com/drewlyton/taildeploy/internal/lockfile"
	"github.com/drewlyton/taildeploy/internal/spec"
)

// State is the single mutable fact a reconciler keeps about a deployment.
type State string

const (
	StateBuilding State = "building"
	StateStarting State = "starting"
	StateLive     State = "live"
	StateFailed   State = "failed"
	StateStopped  State = "stopped"
)

// Terminal reports whether the state is one that later transitions must not
// overwrite. failed and stopped are authoritative: a concurrent stop cannot be
// reversed by an in-flight build finishing.
func (s State) Terminal() bool {
	return s == StateFailed || s == StateStopped
}

// Deployment is a deployment record, the on-disk truth for one deployment.
type Deployment struct {
	Name    string `json:"name"`
	Project string `json:"project"`
	// RepoURL is the clone URL captured from projects.json at creation. Persisting
	// it means a redeploy, a poll converge, or recovery can still reach the
	// source after the project has been removed from projects.json.
	RepoURL string `json:"repo_url,omitempty"`
	Ref     string `json:"ref"`
	Commit  string `json:"commit"`
	// Release is the build-on-disk key of the release this deployment is
	// pointed at: the directory <state_dir>/builds/<project>/<release>. It is
	// set when a build succeeds and preserved when a later build fails, so the
	// record names the release that is actually running even after a failed
	// build moved Commit forward — the garbage collector uses it to tell a
	// running release from an abandoned one. Empty on a record written before
	// the field existed; Release then falls back to Commit.
	Release string `json:"release,omitempty"`

	State State `json:"state"`

	// Build and Run are the effective build and run for this deployment,
	// captured from the create request (falling back to the project's configured
	// defaults). The record — not the config — is what a redeploy and the
	// reconciler read, so a deployment carries its own scripts.
	Build spec.Build `json:"build"`
	Run   spec.Run   `json:"run"`

	// Ephemeral is whether the node is registered as ephemeral (control reaps
	// it when it goes offline). Defaults to true at creation.
	Ephemeral bool `json:"ephemeral"`

	// Temporary marks a deployment whose time is bounded: it is stopped when
	// ExpiresAt passes (never deleted, so it can be resumed), and it is not
	// brought back after a reboot. A record written before this field existed
	// has it false and is therefore persistent. It is a different thing from
	// Ephemeral, which is a property of the node alone.
	Temporary bool `json:"temporary,omitempty"`
	// TTLDays is the lifetime a temporary deployment was created with, kept so
	// a resume renews the window rather than expiring again immediately.
	TTLDays int `json:"ttl_days,omitempty"`
	// ExpiresAt is when a temporary deployment expires. Zero for a persistent
	// one. It is set once at creation and renewed on a resume after expiry.
	ExpiresAt time.Time `json:"expires_at"`

	URL   string `json:"url"`
	Ports []int  `json:"ports"`
	Tag   string `json:"tag"`

	Tracked bool   `json:"tracked"`
	Error   string `json:"error"`

	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
	BuiltAt   time.Time `json:"built_at"`
}

// DefaultTTLDays is the lifetime of a temporary deployment when the creation
// request does not name one: seven days.
const DefaultTTLDays = 7

// Expired reports whether d is a temporary deployment whose expiry has
// passed. A persistent record is never expired, and a temporary record with a
// zero expiry (which creation never writes) is treated as not yet expiring.
func (d Deployment) Expired(now time.Time) bool {
	return d.Temporary && !d.ExpiresAt.IsZero() && !now.Before(d.ExpiresAt)
}

// ErrNotFound is returned when a name has no record on disk.
var ErrNotFound = errors.New("store: deployment not found")

// ErrTerminal is returned when Update would move a terminal record back to a
// non-terminal state without force.
var ErrTerminal = errors.New("store: deployment is in a terminal state")

const (
	recordName = "deployment.json"
	lockName   = ".lock"
)

// Store reads and writes deployment records under a directory. The zero value
// is not usable; obtain one with Open.
type Store struct {
	dir string

	// mu serializes Update within this process. The lockfile on <dir>/.lock
	// does the same across processes.
	mu sync.Mutex
}

// Open opens (creating if necessary) a store rooted at dir, which is the
// daemon's <state_dir>/deployments directory.
func Open(dir string) (*Store, error) {
	if err := fsutil.MkdirAll(dir, 0o755); err != nil {
		return nil, fmt.Errorf("store: create %s: %w", dir, err)
	}
	return &Store{dir: dir}, nil
}

// Get returns the record for name.
func (s *Store) Get(name string) (Deployment, error) {
	if err := validateName(name); err != nil {
		return Deployment{}, err
	}
	return s.read(name)
}

// List returns every record, sorted by name. It returns an empty slice, never
// nil.
func (s *Store) List() ([]Deployment, error) {
	entries, err := os.ReadDir(s.dir)
	if err != nil {
		if os.IsNotExist(err) {
			return []Deployment{}, nil
		}
		return nil, fmt.Errorf("store: list %s: %w", s.dir, err)
	}
	out := []Deployment{}
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		d, err := s.read(e.Name())
		if err != nil {
			if errors.Is(err, ErrNotFound) {
				// A directory with no record yet (or mid-delete); not an error.
				continue
			}
			return nil, fmt.Errorf("store: list %s: %w", e.Name(), err)
		}
		out = append(out, d)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

// Put writes the record atomically, creating name's directory if needed. It
// does not read the existing record to merge it, so it overwrites whatever is
// there, as creation of a fresh record must.
//
// It still takes the lock and refuses to resurrect a terminal record: failed
// and stopped are authoritative, so a Put carrying a stale non-terminal copy
// must not reverse a concurrent stop. Update(force) is the explicit way to
// leave a terminal state.
func (s *Store) Put(d Deployment) error {
	if err := validateName(d.Name); err != nil {
		return err
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	release, err := lockfile.Acquire(filepath.Join(s.dir, lockName))
	if err != nil {
		return err
	}
	defer release()

	if cur, err := s.read(d.Name); err == nil {
		if cur.State.Terminal() && !d.State.Terminal() {
			return fmt.Errorf("store: put %s: %w", d.Name, ErrTerminal)
		}
	} else if !errors.Is(err, ErrNotFound) {
		return err
	}

	return s.write(d.Name, d)
}

// Delete removes the deployment's directory, including its record. It takes
// the lock so it cannot race an Update that is mid-write.
func (s *Store) Delete(name string) error {
	if err := validateName(name); err != nil {
		return err
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	release, err := lockfile.Acquire(filepath.Join(s.dir, lockName))
	if err != nil {
		return err
	}
	defer release()

	path := s.recordPath(name)
	if _, err := os.Stat(path); err != nil {
		if os.IsNotExist(err) {
			return fmt.Errorf("store: %s: %w", name, ErrNotFound)
		}
		return fmt.Errorf("store: stat %s: %w", path, err)
	}
	if err := os.RemoveAll(s.deploymentDir(name)); err != nil {
		return fmt.Errorf("store: remove %s: %w", path, err)
	}
	return nil
}

// Update atomically re-reads the record for name and calls fn on it, then
// writes the result. It returns the written record.
//
// The read-modify-write cycle runs under both the process mutex and a lockfile
// on <dir>/.lock, so it is atomic across goroutines and across processes, and
// fn always sees the current on-disk value — not a copy the caller fetched
// earlier. If the record is gone, Update returns ErrNotFound without calling
// fn.
//
// fn must not call back into the Store; it runs while both locks are held.
//
// failed and stopped are terminal. If the record's on-disk state is terminal
// and fn leaves a non-terminal state, Update returns ErrTerminal without
// writing, unless force is true. Terminal-to-terminal transitions (for example
// failed to stopped) always write.
//
// CreatedAt is first-write metadata and is preserved across every update,
// even if fn overwrites it. The caller sets UpdatedAt and BuiltAt.
func (s *Store) Update(name string, force bool, fn func(*Deployment) error) (Deployment, error) {
	if err := validateName(name); err != nil {
		return Deployment{}, err
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	release, err := lockfile.Acquire(filepath.Join(s.dir, lockName))
	if err != nil {
		return Deployment{}, err
	}
	defer release()

	cur, err := s.read(name)
	if err != nil {
		return Deployment{}, err
	}

	createdAt := cur.CreatedAt
	wasTerminal := cur.State.Terminal()

	if err := fn(&cur); err != nil {
		return Deployment{}, err
	}

	if cur.Name != name {
		return Deployment{}, fmt.Errorf("store: update %s: fn changed Name to %q", name, cur.Name)
	}

	// The caller sets UpdatedAt and BuiltAt; CreatedAt must survive.
	cur.CreatedAt = createdAt

	if wasTerminal && !cur.State.Terminal() && !force {
		return Deployment{}, fmt.Errorf("store: update %s: %w", name, ErrTerminal)
	}

	if err := s.write(name, cur); err != nil {
		return Deployment{}, err
	}
	return cur, nil
}

// read loads and validates the record at <dir>/<name>/deployment.json.
func (s *Store) read(name string) (Deployment, error) {
	path := s.recordPath(name)
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return Deployment{}, fmt.Errorf("store: %s: %w", name, ErrNotFound)
		}
		return Deployment{}, fmt.Errorf("store: read %s: %w", path, err)
	}
	var d Deployment
	if err := json.Unmarshal(data, &d); err != nil {
		return Deployment{}, fmt.Errorf("store: decode %s: %w", path, err)
	}
	if d.Name != name {
		return Deployment{}, fmt.Errorf("store: %s: record Name %q does not match its path", name, d.Name)
	}
	return d, nil
}

// write marshals d and writes it to <dir>/<name>/deployment.json atomically.
func (s *Store) write(name string, d Deployment) error {
	dir := s.deploymentDir(name)
	if err := fsutil.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("store: create %s: %w", dir, err)
	}
	data, err := json.MarshalIndent(d, "", "  ")
	if err != nil {
		return fmt.Errorf("store: encode %s: %w", name, err)
	}
	data = append(data, '\n')
	if err := fsutil.WriteFileAtomic(filepath.Join(dir, recordName), data); err != nil {
		return fmt.Errorf("store: write %s: %w", name, err)
	}
	return nil
}

func (s *Store) deploymentDir(name string) string {
	return filepath.Join(s.dir, name)
}

func (s *Store) recordPath(name string) string {
	return filepath.Join(s.dir, name, recordName)
}

// validateName rejects a name that would escape its directory or that is not a
// single path element: empty, ".", "..", or anything containing a separator.
func validateName(name string) error {
	if name == "" {
		return errors.New("store: empty deployment name")
	}
	if name == "." || name == ".." {
		return fmt.Errorf("store: invalid deployment name %q", name)
	}
	if strings.ContainsRune(name, '/') {
		return fmt.Errorf("store: invalid deployment name %q", name)
	}
	return nil
}
