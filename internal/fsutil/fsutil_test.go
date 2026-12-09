package fsutil

import (
	"os"
	"path/filepath"
	"testing"
)

func TestWriteFileAtomicWritesAndOverwrites(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "record.json")

	if err := WriteFileAtomic(path, []byte("first\n")); err != nil {
		t.Fatalf("WriteFileAtomic: %v", err)
	}
	if got := readFile(t, path); got != "first\n" {
		t.Fatalf("content = %q, want %q", got, "first\n")
	}

	if err := WriteFileAtomic(path, []byte("second\n")); err != nil {
		t.Fatalf("WriteFileAtomic (overwrite): %v", err)
	}
	if got := readFile(t, path); got != "second\n" {
		t.Fatalf("content = %q, want %q", got, "second\n")
	}
}

// TestWriteFileAtomicLeavesNoTempFile pins that a successful write cleans up
// its temp file: the destination directory holds exactly the target and
// nothing else.
func TestWriteFileAtomicLeavesNoTempFile(t *testing.T) {
	dir := t.TempDir()
	if err := WriteFileAtomic(filepath.Join(dir, "record.json"), []byte("x")); err != nil {
		t.Fatalf("WriteFileAtomic: %v", err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != "record.json" {
		var names []string
		for _, e := range entries {
			names = append(names, e.Name())
		}
		t.Fatalf("directory = %v, want exactly [record.json]", names)
	}
}

func TestWriteFileAtomicMissingDirErrors(t *testing.T) {
	path := filepath.Join(t.TempDir(), "missing", "record.json")
	if err := WriteFileAtomic(path, []byte("x")); err == nil {
		t.Fatal("WriteFileAtomic into a missing directory: want error, got nil")
	}
}

func TestMkdirAllClearsWriteForOthers(t *testing.T) {
	base := t.TempDir()

	// A new directory: os.MkdirAll's mode is the umask's business, this is not.
	dir := filepath.Join(base, "a", "b")
	if err := MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	if got := perm(t, dir); got&0o022 != 0 {
		t.Errorf("new dir mode = %04o, want no group or other write", got)
	}

	// An existing directory that is looser than asked for is narrowed, which is
	// what os.MkdirAll would not do: a release root `git clone` made 0775 stays
	// 0775 for as long as the build lives there.
	loose := filepath.Join(base, "loose")
	if err := os.Mkdir(loose, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(loose, 0o775); err != nil {
		t.Fatal(err)
	}
	if err := MkdirAll(loose, 0o755); err != nil {
		t.Fatalf("MkdirAll on an existing looser dir: %v", err)
	}
	if got := perm(t, loose); got != 0o755 {
		t.Errorf("loose dir mode = %04o, want 0755", got)
	}

	// An existing directory the operator made tighter is left alone: clearing
	// the write-for-others bits must never widen a directory.
	tight := filepath.Join(base, "tight")
	if err := os.Mkdir(tight, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(tight, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := MkdirAll(tight, 0o755); err != nil {
		t.Fatalf("MkdirAll on an existing tighter dir: %v", err)
	}
	if got := perm(t, tight); got != 0o700 {
		t.Errorf("tight dir mode = %04o, want 0700 (MkdirAll must not widen)", got)
	}

	// A caller asking for less than the directory has gets less: the scratch
	// dir a build is handed as TMPDIR is 0700 even if a killed build left one
	// behind that was wider.
	private := filepath.Join(base, "private")
	if err := os.Mkdir(private, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(private, 0o775); err != nil {
		t.Fatal(err)
	}
	if err := MkdirAll(private, 0o700); err != nil {
		t.Fatalf("MkdirAll on an existing wider dir: %v", err)
	}
	if got := perm(t, private); got != 0o700 {
		t.Errorf("private dir mode = %04o, want 0700", got)
	}
}

// TestSealPathClosesEveryAncestor pins the walk a toolchain makes on TMPDIR: a
// path under a directory writable by others is refused, wherever on the path
// that directory is — a writable directory three levels up is as fatal as the
// parent — and a directory that is already closed is left alone.
func TestSealPathClosesEveryAncestor(t *testing.T) {
	base := t.TempDir()
	// A path shaped like a real one: a loose install directory, a closed one
	// inside it, then the directory a build would use.
	install := filepath.Join(base, "install")
	closed := filepath.Join(install, "closed")
	leaf := filepath.Join(closed, "leaf")
	for _, d := range []string{install, closed, leaf} {
		if err := os.Mkdir(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	// Only install is loose, so only install is the change to expect: what a
	// temp dir's own mode is belongs to the test harness.
	if err := os.Chmod(base, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(install, 0o775); err != nil {
		t.Fatal(err)
	}

	changed, err := SealPath(leaf)
	if err != nil {
		t.Fatalf("SealPath: %v", err)
	}
	if len(changed) != 1 || changed[0] != install {
		t.Errorf("SealPath changed %v, want exactly [%s]", changed, install)
	}
	if got := perm(t, install); got != 0o755 {
		t.Errorf("install dir mode = %04o, want 0755", got)
	}
	if got := perm(t, closed); got != 0o755 {
		t.Errorf("closed dir mode = %04o, want it left alone", got)
	}

	// A path that is already sealed is not an error and not a change.
	changed, err = SealPath(leaf)
	if err != nil {
		t.Fatalf("SealPath on a sealed path: %v", err)
	}
	if len(changed) != 0 {
		t.Errorf("SealPath changed %v on a sealed path, want nothing", changed)
	}
}

func TestWritableDirNarrowsAnExistingDir(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "loose")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o775); err != nil {
		t.Fatal(err)
	}
	if err := WritableDir(dir); err != nil {
		t.Fatalf("WritableDir: %v", err)
	}
	if got := perm(t, dir); got&0o022 != 0 {
		t.Errorf("WritableDir left %04o, want no group or other write", got)
	}
}

func TestWritableDirCreatesAndAccepts(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "a", "b")
	if err := WritableDir(dir); err != nil {
		t.Fatalf("WritableDir(%s): %v", dir, err)
	}
	info, err := os.Stat(dir)
	if err != nil || !info.IsDir() {
		t.Fatalf("WritableDir did not create %s: %v", dir, err)
	}
	// Idempotent on an existing directory.
	if err := WritableDir(dir); err != nil {
		t.Fatalf("WritableDir on an existing dir: %v", err)
	}
}

func TestWritableDirRefusesPathThatIsAFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(path, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := WritableDir(path); err == nil {
		t.Fatal("WritableDir on a regular file: want error, got nil")
	}
}

func TestWritableDirRefusesUnwritableDir(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root bypasses directory permissions")
	}
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o755) })
	if err := WritableDir(dir); err == nil {
		t.Fatal("WritableDir on a read-only directory: want error, got nil")
	}
}

func TestFreeBytes(t *testing.T) {
	free, err := FreeBytes(t.TempDir())
	if err != nil {
		t.Fatalf("FreeBytes: %v", err)
	}
	if free <= 0 {
		t.Errorf("FreeBytes = %d, want > 0", free)
	}
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func perm(t *testing.T, path string) os.FileMode {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	return info.Mode().Perm()
}
