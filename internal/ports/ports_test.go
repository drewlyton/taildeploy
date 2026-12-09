package ports

import (
	"errors"
	"fmt"
	"net"
	"os"
	"reflect"
	"sync"
	"testing"
)

func openAllocator(t *testing.T) *Allocator {
	t.Helper()
	a, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	return a
}

// restoreMinPort registers a cleanup that returns MinPort to its production
// value. Call it before mutating MinPort in a test.
func restoreMinPort(t *testing.T) {
	t.Helper()
	t.Cleanup(func() { MinPort = 20000 })
}

func readPortsFile(t *testing.T, a *Allocator) []byte {
	t.Helper()
	data, err := os.ReadFile(a.path)
	if err != nil {
		t.Fatalf("read %s: %v", a.path, err)
	}
	return data
}

func TestBlockAllocatesContiguousBlock(t *testing.T) {
	for _, n := range []int{1, 2, 3} {
		t.Run(fmt.Sprintf("n=%d", n), func(t *testing.T) {
			a := openAllocator(t)
			ports, err := a.Block("app", n)
			if err != nil {
				t.Fatalf("Block: %v", err)
			}
			if len(ports) != n {
				t.Fatalf("got %d ports, want %d", len(ports), n)
			}
			for i, p := range ports {
				if p != ports[0]+i {
					t.Fatalf("block %v is not contiguous", ports)
				}
			}
			if ports[0] < MinPort {
				t.Fatalf("block starts at %d, below MinPort %d", ports[0], MinPort)
			}
		})
	}
}

func TestBlockSameNameReturnsSameBlock(t *testing.T) {
	a := openAllocator(t)
	first, err := a.Block("app", 3)
	if err != nil {
		t.Fatal(err)
	}
	second, err := a.Block("app", 3)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(first, second) {
		t.Fatalf("Block(app,3) = %v then %v; must be identical", first, second)
	}
}

func TestBlockPersistsAcrossReopen(t *testing.T) {
	dir := t.TempDir()

	a, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	before, err := a.Block("app", 2)
	if err != nil {
		t.Fatal(err)
	}

	reopened, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	after, err := reopened.Block("app", 2)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(before, after) {
		t.Fatalf("block moved across reopen: %v vs %v", before, after)
	}

	// A fresh Allocator reads the existing file rather than reallocating.
	got, ok := reopened.Snapshot()["app"]
	if !ok || !reflect.DeepEqual(got, before) {
		t.Fatalf("Snapshot()[app] = %v, %v; want %v, true", got, ok, before)
	}
}

// TestExistingBlockSurvivesARequestedSizeChange pins that the requested size is
// honoured only on the first allocation. Resizing an existing block could move
// PORT0, which the node is pinned to, so a later call with a different size
// returns the original block and rewrites nothing.
func TestExistingBlockSurvivesARequestedSizeChange(t *testing.T) {
	a := openAllocator(t)
	first, err := a.Block("app", 3)
	if err != nil {
		t.Fatal(err)
	}
	before := readPortsFile(t, a)

	got, err := a.Block("app", 4)
	if err != nil {
		t.Fatalf("Block(app, 4) = %v, want the existing block", err)
	}
	if !reflect.DeepEqual(got, first) {
		t.Fatalf("Block(app, 4) = %v, want the existing %v", got, first)
	}
	if after := readPortsFile(t, a); !reflect.DeepEqual(before, after) {
		t.Fatal("ports.json changed when an existing block was requested with a new size")
	}
}

func TestBlockRejectsZeroOrNegativeSize(t *testing.T) {
	a := openAllocator(t)
	for _, n := range []int{0, -1} {
		if _, err := a.Block("app", n); err == nil {
			t.Fatalf("Block(app, %d) = nil error, want error", n)
		}
	}
}

func TestBlockSkipsAlreadyBoundPort(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	bound := ln.Addr().(*net.TCPAddr).Port

	restoreMinPort(t)
	MinPort = bound

	a := openAllocator(t)
	ports, err := a.Block("app", 1)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range ports {
		if p == bound {
			t.Fatalf("allocated port %d that is already bound on 127.0.0.1", bound)
		}
	}
}

func TestBlockExhaustionReturnsErrNoPorts(t *testing.T) {
	restoreMinPort(t)
	MinPort = 65530

	a := openAllocator(t)
	// 65530..65537 runs past the 65535 port limit, so no base can ever fit.
	_, err := a.Block("app", 8)
	if !errors.Is(err, ErrNoPorts) {
		t.Fatalf("err = %v, want ErrNoPorts", err)
	}
	if _, statErr := os.Stat(a.path); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("expected no ports.json after failed allocation, stat err = %v", statErr)
	}
}

func TestBlockConcurrentDifferentNamesDoNotOverlap(t *testing.T) {
	a := openAllocator(t)
	const goroutines = 32
	const size = 4

	results := make([][]int, goroutines)
	errs := make([]error, goroutines)
	var wg sync.WaitGroup
	for i := 0; i < goroutines; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			results[i], errs[i] = a.Block(fmt.Sprintf("app-%d", i), size)
		}(i)
	}
	wg.Wait()

	seen := map[int]string{}
	for i := 0; i < goroutines; i++ {
		if errs[i] != nil {
			t.Fatalf("Block(app-%d): %v", i, errs[i])
		}
		ports := results[i]
		if len(ports) != size {
			t.Fatalf("app-%d: got %d ports, want %d", i, len(ports), size)
		}
		for j, p := range ports {
			if p != ports[0]+j {
				t.Fatalf("app-%d: block %v is not contiguous", i, ports)
			}
			if owner, ok := seen[p]; ok {
				t.Fatalf("port %d allocated to both %s and app-%d", p, owner, i)
			}
			seen[p] = fmt.Sprintf("app-%d", i)
		}
	}
}

func TestReleaseReturnsBlockToPool(t *testing.T) {
	a := openAllocator(t)
	first, err := a.Block("app", 1)
	if err != nil {
		t.Fatal(err)
	}

	if err := a.Release("app"); err != nil {
		t.Fatal(err)
	}
	if _, ok := a.Snapshot()["app"]; ok {
		t.Fatal("Snapshot()[app] = true after Release, want false")
	}

	// Releasing an unknown name is a no-op.
	if err := a.Release("missing"); err != nil {
		t.Fatal(err)
	}

	// A new name now reclaims the freed port: it was the lowest free port.
	second, err := a.Block("other", 1)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(first, second) {
		t.Fatalf("released port not reused: first %v, second %v", first, second)
	}
}

func TestSnapshotUnknownName(t *testing.T) {
	a := openAllocator(t)
	if _, ok := a.Snapshot()["missing"]; ok {
		t.Fatal("Snapshot()[missing] = true, want false")
	}
}

func TestSnapshotReturnsCopy(t *testing.T) {
	a := openAllocator(t)
	block, err := a.Block("app", 2)
	if err != nil {
		t.Fatal(err)
	}

	snap := a.Snapshot()
	snap["app"][0] = 1
	snap["extra"] = []int{9}

	got, ok := a.Snapshot()["app"]
	if !ok || !reflect.DeepEqual(got, block) {
		t.Fatalf("mutating Snapshot leaked into the database: Snapshot()[app] = %v, %v; want %v, true", got, ok, block)
	}
	if _, ok := a.Snapshot()["extra"]; ok {
		t.Fatal("mutating Snapshot's map leaked a name into the database")
	}
}
