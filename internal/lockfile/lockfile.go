// Package lockfile takes an exclusive advisory lock on a path, so that two
// taildeploy processes cannot read-modify-write the same state file at once.
//
// The CLI is one process per invocation, which means a user can run `up` and
// `down` concurrently. The store and the port allocator both need their
// read-modify-write cycle to be atomic across processes, not merely across
// goroutines, and this is that primitive.
//
// The lock is held by the open file description, so it is released when the
// process exits even if the caller forgets, and it is not inherited across a
// fork/exec in a way that would deadlock a child.
package lockfile

import (
	"fmt"
	"os"
	"syscall"
)

// Acquire takes an exclusive lock on path, creating the file if needed, and
// returns a function that releases it. Acquire blocks until the lock is
// available. The release function is safe to call once.
//
// The lock file is never removed: another process may hold it open, and
// unlinking it would let a third process take a lock on a different inode.
// Lock files are a few bytes.
func Acquire(path string) (release func() error, err error) {
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, fmt.Errorf("lockfile: open %s: %w", path, err)
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		f.Close()
		return nil, fmt.Errorf("lockfile: lock %s: %w", path, err)
	}
	return func() error {
		// Closing the descriptor releases the lock; the explicit unlock is
		// belt-and-braces so a caller that keeps a copy of the fd cannot.
		_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
		return f.Close()
	}, nil
}
