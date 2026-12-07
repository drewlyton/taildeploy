package jobs

import (
	"errors"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestRunReturnsFnError(t *testing.T) {
	r := New()
	want := errors.New("boom")
	if err := r.Run("x", func() error { return want }); err != want {
		t.Fatalf("err = %v, want %v", err, want)
	}
	if err := r.Run("x", func() error { return nil }); err != nil {
		t.Fatalf("err = %v, want nil", err)
	}
}

// Same-name runs must not overlap. If the per-name gate were removed, the
// Gosched inside fn would let a second run enter before the first returns.
func TestRunSameNameSerialized(t *testing.T) {
	r := New()
	const n = 64
	var inFlight atomic.Int32
	var max atomic.Int32

	var wg sync.WaitGroup
	wg.Add(n)
	for i := 0; i < n; i++ {
		go func() {
			defer wg.Done()
			_ = r.Run("x", func() error {
				if cur := inFlight.Add(1); cur > max.Load() {
					max.Store(cur)
				}
				runtime.Gosched()
				inFlight.Add(-1)
				return nil
			})
		}()
	}
	wg.Wait()

	if got := max.Load(); got != 1 {
		t.Fatalf("same-name runs overlapped: max in-flight = %d", got)
	}
}

// Concurrent calls for the same name run in FIFO order. Competing goroutines
// give no deterministic arrival order, so the test pins each waiter's arrival
// by confirming it has enqueued (under the runner's own lock) before
// releasing the next waiter to call Run. The runs must complete 1,2,3.
func TestRunSameNameFIFO(t *testing.T) {
	r := New()

	// Seed: hold "x" busy so the waiters below actually queue behind it.
	seedStarted := make(chan struct{})
	releaseSeed := make(chan struct{})
	go func() {
		_ = r.Run("x", func() error {
			close(seedStarted)
			<-releaseSeed
			return nil
		})
	}()
	<-seedStarted

	var order []int
	var mu sync.Mutex
	var wg sync.WaitGroup

	const n = 3
	for i := 1; i <= n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_ = r.Run("x", func() error {
				mu.Lock()
				order = append(order, i)
				mu.Unlock()
				return nil
			})
		}(i)

		// Wait deterministically until waiter i has taken its place in the
		// queue (enqueue happens under r.mu). Once the queue holds i waiters,
		// waiters 1..i are present in order, because earlier iterations pinned
		// their arrival the same way.
		r.mu.Lock()
		s := r.slots["x"]
		for len(s.queue) < i {
			r.mu.Unlock()
			runtime.Gosched()
			r.mu.Lock()
			s = r.slots["x"]
		}
		r.mu.Unlock()
	}

	close(releaseSeed)
	wg.Wait()

	want := []int{1, 2, 3}
	if len(order) != len(want) {
		t.Fatalf("ran %d times, want %d (order=%v)", len(order), len(want), order)
	}
	for i := range want {
		if order[i] != want[i] {
			t.Fatalf("order = %v, want %v", order, want)
		}
	}
}

// Different names must not block each other: two jobs on distinct names run at
// the same time.
func TestRunDifferentNamesConcurrent(t *testing.T) {
	r := New()
	entered := make(chan string, 2)
	release := make(chan struct{})

	var wg sync.WaitGroup
	for _, name := range []string{"a", "b"} {
		wg.Add(1)
		go func(name string) {
			defer wg.Done()
			_ = r.Run(name, func() error {
				entered <- name
				<-release
				return nil
			})
		}(name)
	}

	// Both jobs must enter before either is released; if the runner serialized
	// across all names the second never enters and this read times out.
	seen := map[string]bool{}
	for i := 0; i < 2; i++ {
		select {
		case name := <-entered:
			seen[name] = true
		case <-time.After(5 * time.Second):
			t.Fatal("jobs on different names did not run concurrently")
		}
	}
	close(release)
	wg.Wait()

	if !seen["a"] || !seen["b"] {
		t.Fatalf("not both names ran: %v", seen)
	}
}

// A panicking fn must not leave the per-name slot locked: the next Run with
// the same name still proceeds.
func TestRunPanicReleasesSlot(t *testing.T) {
	r := New()

	panicked := make(chan struct{})
	go func() {
		defer func() {
			if recover() != nil {
				close(panicked)
			}
		}()
		_ = r.Run("x", func() error { panic("boom") })
	}()

	select {
	case <-panicked:
	case <-time.After(5 * time.Second):
		t.Fatal("panic was not propagated from Run")
	}

	done := make(chan struct{})
	go func() {
		defer close(done)
		if err := r.Run("x", func() error { return nil }); err != nil {
			t.Errorf("second run: %v", err)
			return
		}
	}()

	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("slot remained locked after panic")
	}
}
