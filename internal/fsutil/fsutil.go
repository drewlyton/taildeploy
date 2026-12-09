// Package fsutil holds the two filesystem primitives the state stores share:
// an atomic, durable file write and a writable-directory check.
//
// Four stores (deployments, projects, builds, ports) and two callers (config,
// preflight) each grew their own copy of the write-and-probe dance. This is
// that dance once, so a fix to the fsync or rename ordering lands everywhere.
package fsutil

import (
	"fmt"
	"os"
	"path/filepath"
	"syscall"
)

// WriteFileAtomic writes data to path via a temp file in the same directory,
// fsyncs the file, renames it over path, and fsyncs the directory so the
// rename itself survives a crash. A reader therefore sees the old bytes or the
// new bytes, never a torn file.
//
// path's directory must already exist. The temp file is created in that same
// directory so the rename is atomic within one filesystem.
func WriteFileAtomic(path string, data []byte) error {
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, "."+filepath.Base(path)+"-*.tmp")
	if err != nil {
		return fmt.Errorf("create temp in %s: %w", dir, err)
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
	if err := os.Rename(name, path); err != nil {
		os.Remove(name)
		return fmt.Errorf("rename over %s: %w", path, err)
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

// WritableDir creates dir if needed and proves it is writable by writing and
// removing a temporary file. Creating then testing matters because a directory
// may exist without write permission, and a missing one may exist somewhere
// whose parent refuses to give it to us.
func WritableDir(dir string) error {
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

// FreeBytes reports the space in bytes available to an unprivileged process on
// the filesystem containing path. It is Bavail, not Bfree: reserved blocks a
// non-root process cannot use do not count as free.
func FreeBytes(path string) (int64, error) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(path, &st); err != nil {
		return 0, fmt.Errorf("statfs %s: %w", path, err)
	}
	return int64(st.Bavail) * int64(st.Bsize), nil
}
