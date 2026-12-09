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
