// Package jobs serializes in-process work per name.
//
// The API dispatches async creation and redeploy through a Runner so that at
// most one such job runs per deployment name at a time. Concurrent Run calls
// for the same name run one at a time, in the order they arrive (FIFO);
// different names run independently. fn must observe its own cancellation —
// the runner does not cancel it.
package jobs

import "sync"

// Runner serializes Run calls per name. The zero value is not usable; obtain
// one with New.
type Runner struct {
	mu    sync.Mutex
	slots map[string]*slot
}

// slot is one name's state: whether a run is in flight, and the FIFO queue of
// waiters (in arrival order) behind it.
type slot struct {
	running bool
	queue   []chan struct{}
}

// New returns a Runner with no busy names.
//
// Finished per-name slots are intentionally retained: a name used once keeps a
// small slot entry for the life of the process. Names are bounded by
// deployments, so this is bounded and avoids the release-ordering subtlety of
// deleting an idle slot that a waiter is about to enqueue on.
func New() *Runner {
	return &Runner{slots: make(map[string]*slot)}
}

// Run runs fn once the name is free, and returns fn's error. Concurrent calls
// for the same name run one at a time, in FIFO order; different names do not
// block each other. A panic in fn still releases the name.
func (r *Runner) Run(name string, fn func() error) error {
	r.mu.Lock()
	s := r.slots[name]
	if s == nil {
		s = &slot{}
		r.slots[name] = s
	}
	if !s.running {
		s.running = true
		r.mu.Unlock()
		return r.finish(s, fn)
	}
	// The name is busy: take a place at the tail of the FIFO queue and wait
	// for the slot to be handed over.
	wait := make(chan struct{})
	s.queue = append(s.queue, wait)
	r.mu.Unlock()

	<-wait
	return r.finish(s, fn)
}

// finish runs fn and then hands the slot to the next queued waiter, or marks
// the slot idle if no one is waiting. The deferred handoff runs even when fn
// panics, so a panicking job never leaves the name locked.
func (r *Runner) finish(s *slot, fn func() error) error {
	defer func() {
		r.mu.Lock()
		if len(s.queue) > 0 {
			next := s.queue[0]
			s.queue = s.queue[1:]
			close(next) // the next waiter is now running; s.running stays true
		} else {
			s.running = false
		}
		r.mu.Unlock()
	}()
	return fn()
}
