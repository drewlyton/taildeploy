// Package ports allocates stable, contiguous blocks of local ports for
// deployments.
//
// A deployment's port block must never move between releases: the node is
// pointed at 127.0.0.1:<port0> for its whole life, and a moved block would
// mean re-pointing the node, which means restarting it and losing the stable
// URL. The allocator therefore persists every block and returns the same block
// for the same name forever — across calls, and across processes — until the
// block is explicitly released.
package ports

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"

	"github.com/drewlyton/taildeploy/internal/lockfile"
)

// MinPort is where the scan for a free block begins. It is a package variable
// only so tests can move it to force exhaustion quickly; production never
// changes it after init.
var MinPort = 20000

// maxPort is the highest valid TCP port number. The last usable base for a
// block of n is maxPort - n + 1.
const maxPort = 65535

var (
	// ErrNoPorts reports that no suitable block exists between MinPort and
	// the port-number limit.
	ErrNoPorts = errors.New("ports: no free port block")

	// ErrBlockChanged reports that a name already has a block of a different
	// size. The existing block is left untouched.
	ErrBlockChanged = errors.New("ports: block size changed")
)

// Allocator hands out blocks from a per-state-dir port database.
type Allocator struct {
	stateDir string
	path     string // <stateDir>/ports.json
	lockPath string // <stateDir>/ports.json.lock
}

// Open returns an Allocator whose database lives at <stateDir>/ports.json. It
// reads the file, but the file itself is created lazily on the first
// allocation; a missing file is an empty database, not an error.
func Open(stateDir string) (*Allocator, error) {
	a := &Allocator{
		stateDir: stateDir,
		path:     filepath.Join(stateDir, "ports.json"),
		lockPath: filepath.Join(stateDir, "ports.json.lock"),
	}
	if _, err := a.load(); err != nil {
		return nil, err
	}
	return a, nil
}

// Block returns the stable contiguous block of n ports for name, allocating and
// persisting it when the name is new. A later call, in this or another process,
// returns the identical block. If the name already exists with a different
// length, Block returns ErrBlockChanged and leaves the database unchanged. n
// must be at least 1.
func (a *Allocator) Block(name string, n int) ([]int, error) {
	if n < 1 {
		return nil, fmt.Errorf("ports: block %q of %d ports: size must be at least 1", name, n)
	}

	release, err := lockfile.Acquire(a.lockPath)
	if err != nil {
		return nil, err
	}
	defer release()

	db, err := a.load()
	if err != nil {
		return nil, err
	}

	if existing, ok := db[name]; ok {
		if len(existing) != n {
			return nil, ErrBlockChanged
		}
		return copyPorts(existing), nil
	}

	block, err := allocate(db, n)
	if err != nil {
		return nil, err
	}
	db[name] = block
	if err := a.persist(db); err != nil {
		return nil, err
	}
	return copyPorts(block), nil
}

// Assigned returns the block currently assigned to name, if any. The returned
// slice is a copy.
func (a *Allocator) Assigned(name string) ([]int, bool) {
	db, err := a.load()
	if err != nil {
		return nil, false
	}
	ports, ok := db[name]
	if !ok {
		return nil, false
	}
	return copyPorts(ports), true
}

// Release forgets the block assigned to name, if any, so its ports become
// available again. Releasing a name that has no block is a no-op.
func (a *Allocator) Release(name string) error {
	release, err := lockfile.Acquire(a.lockPath)
	if err != nil {
		return err
	}
	defer release()

	db, err := a.load()
	if err != nil {
		return err
	}
	if _, ok := db[name]; !ok {
		return nil
	}
	delete(db, name)
	return a.persist(db)
}

// Snapshot returns a copy of the whole port database, mapping names to blocks.
func (a *Allocator) Snapshot() map[string][]int {
	db, err := a.load()
	if err != nil {
		return map[string][]int{}
	}
	out := make(map[string][]int, len(db))
	for name, ports := range db {
		out[name] = copyPorts(ports)
	}
	return out
}

// allocate finds the lowest base at or above MinPort such that base..base+n-1
// are all unused by any existing block and none is already bound on
// 127.0.0.1.
func allocate(db map[string][]int, n int) ([]int, error) {
	used := make(map[int]bool)
	for _, ports := range db {
		for _, p := range ports {
			used[p] = true
		}
	}

	last := maxPort - n + 1
	for base := MinPort; base <= last; base++ {
		if blockUsed(used, base, n) {
			continue
		}
		if !portsBindable(base, n) {
			continue
		}
		block := make([]int, n)
		for i := range block {
			block[i] = base + i
		}
		return block, nil
	}
	return nil, ErrNoPorts
}

// blockUsed reports whether any port in base..base+n-1 appears in used.
func blockUsed(used map[int]bool, base, n int) bool {
	for i := 0; i < n; i++ {
		if used[base+i] {
			return true
		}
	}
	return false
}

// portsBindable reports whether every port in base..base+n-1 can be bound on
// 127.0.0.1. It opens a probe listener per port and closes each one; a port
// already held by another process fails to bind and rejects the candidate.
func portsBindable(base, n int) bool {
	listeners := make([]net.Listener, 0, n)
	for i := 0; i < n; i++ {
		ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", base+i))
		if err != nil {
			for _, l := range listeners {
				l.Close()
			}
			return false
		}
		listeners = append(listeners, ln)
	}
	for _, l := range listeners {
		l.Close()
	}
	return true
}

// load reads the database, treating a missing file as an empty one.
func (a *Allocator) load() (map[string][]int, error) {
	data, err := os.ReadFile(a.path)
	if errors.Is(err, os.ErrNotExist) {
		return map[string][]int{}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("ports: read %s: %w", a.path, err)
	}
	var db map[string][]int
	if err := json.Unmarshal(data, &db); err != nil {
		return nil, fmt.Errorf("ports: parse %s: %w", a.path, err)
	}
	if db == nil {
		db = map[string][]int{}
	}
	return db, nil
}

// persist writes the database atomically via a temporary file and rename, with
// fsync so a crash never leaves a torn ports.json.
func (a *Allocator) persist(db map[string][]int) error {
	data, err := json.MarshalIndent(db, "", "  ")
	if err != nil {
		return fmt.Errorf("ports: encode: %w", err)
	}
	data = append(data, '\n')

	tmp, err := os.CreateTemp(a.stateDir, "ports-*.tmp")
	if err != nil {
		return fmt.Errorf("ports: create temp in %s: %w", a.stateDir, err)
	}
	tmpName := tmp.Name()
	defer func() {
		if tmpName != "" {
			_ = os.Remove(tmpName)
		}
	}()

	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return fmt.Errorf("ports: write temp: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return fmt.Errorf("ports: sync temp: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("ports: close temp: %w", err)
	}
	if err := os.Rename(tmpName, a.path); err != nil {
		return fmt.Errorf("ports: rename into place: %w", err)
	}
	tmpName = "" // renamed; the deferred remove must not unlink it

	// fsync the directory so the rename itself is durable wherever the
	// filesystem supports it. A failure here does not undo the write.
	if dir, err := os.Open(a.stateDir); err == nil {
		_ = dir.Sync()
		_ = dir.Close()
	}
	return nil
}

// copyPorts returns a fresh copy of in so callers cannot mutate the database.
func copyPorts(in []int) []int {
	out := make([]int, len(in))
	copy(out, in)
	return out
}
