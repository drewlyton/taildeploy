// Package fsutil holds the filesystem primitives the state stores share: an
// atomic, durable file write, a directory that taildeploy owns outright, and a
// writable-directory check.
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

// MkdirAll is os.MkdirAll with the result pinned to something the caller asked
// for: dir is left no wider than perm, and never writable by group or other,
// whether it was just created or already existed. Its parents are created as
// os.MkdirAll would create them.
//
// Two things make the mode of a directory taildeploy creates something it has
// to state rather than inherit. os.MkdirAll narrows the mode it is given by the
// process umask, and the systemd user manager starts a unit with umask 0002,
// so a daemon installed as a user unit makes 0775 directories. So does every
// child it runs: `git clone` creates a destination's leading directories
// 0777 &^ umask, which is how a release root comes out group-writable even
// though internal/build asks for 0755.
//
// That matters beyond tidiness. A build's scratch directory lives inside the
// release root and is what the toolchain is handed as TMPDIR, and a tool that
// materializes a cache there refuses a path whose ancestors grant other users
// write access — napi-rs-backed native bindings, among others, which surface as
// a build failure with nothing in it about permissions. Clearing bits (rather
// than chmod-ing to an exact mode) also never widens a directory the operator
// deliberately made tighter.
func MkdirAll(dir string, perm os.FileMode) error {
	if err := os.MkdirAll(dir, perm); err != nil {
		return err
	}
	info, err := os.Stat(dir)
	if err != nil {
		return err
	}
	mode := info.Mode().Perm()
	if narrowed := mode & perm &^ 0o022; narrowed != mode {
		if err := os.Chmod(dir, narrowed); err != nil {
			return fmt.Errorf("narrow %s from %04o to %04o: %w", dir, mode, narrowed, err)
		}
	}
	return nil
}

// SealPath clears the group- and other-write bits on dir and on every directory
// above it, up to but not including the filesystem root, and returns the
// directories it changed. A directory that is already closed, or that is sticky
// (the sticky bit is what makes a shared /tmp safe to use), is left alone. A
// directory whose mode the caller cannot change is an error naming it: the
// caller needs a path nothing else can write, and must not carry on as if it
// had one.
//
// The walk goes all the way up rather than stopping at the first closed
// directory, because that is what a tool handed TMPDIR does: a directory
// writable by others three levels above the scratch dir is as fatal as the
// parent. The directories above a state dir belong to the operator — the
// install directory the state dir was created in, a home directory — so their
// modes cannot be assumed the way the state tree's can, and mending them is the
// only way a build's TMPDIR is usable on the ordinary host where a login umask
// of 002 made them 0775.
func SealPath(dir string) ([]string, error) {
	var changed []string
	for d := dir; ; {
		parent := filepath.Dir(d)
		if parent == d || d == "/" {
			break
		}
		info, err := os.Stat(d)
		if err != nil {
			return changed, err
		}
		mode := info.Mode()
		if mode.Perm()&0o022 == 0 || mode&os.ModeSticky != 0 {
			d = parent
			continue
		}
		narrowed := mode.Perm() &^ 0o022
		if err := os.Chmod(d, narrowed); err != nil {
			return changed, fmt.Errorf("%s is %04o, writable by another account, and cannot be narrowed: chmod %04o %s: %w", d, mode.Perm(), narrowed, d, err)
		}
		changed = append(changed, d)
		d = parent
	}
	return changed, nil
}

// WritableDir creates dir if needed and proves it is writable by writing and
// removing a temporary file. Creating then testing matters because a directory
// may exist without write permission, and a missing one may exist somewhere
// whose parent refuses to give it to us. The directory is left not writable by
// anyone but its owner (see MkdirAll).
func WritableDir(dir string) error {
	if err := MkdirAll(dir, 0o755); err != nil {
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
