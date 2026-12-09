package reconcile

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/drewlyton/taildeploy/internal/store"
)

// Runner serializes work per name. *jobs.Runner satisfies it, and the daemon
// passes the same instance to the API and to the Loop so a poll converge and an
// API create/redeploy/stop for one deployment share a single slot and never
// overlap (docs/07 invariant 3).
type Runner interface {
	Run(name string, fn func() error) error
}

// Lister lists deployment records. *store.Store satisfies it.
type Lister interface {
	List() ([]store.Deployment, error)
}

// Converger converges one named deployment to its ref's current commit, or
// stops one whose temporary lifetime has passed. The Orchestrator implements
// it; the Loop depends on the interface so it can be tested without git,
// systemd, or a tailnet.
type Converger interface {
	Converge(ctx context.Context, name string) (store.Deployment, error)
	// StopExpired stops a temporary deployment whose expiry has passed. It is
	// a no-op when the record is gone, no longer temporary, no longer expired,
	// or already stopped, so a stale scheduled stop is harmless.
	StopExpired(ctx context.Context, name string) error
}

// LoopOptions configures a Loop. Store, Converger, and Runner are required.
type LoopOptions struct {
	Store     Lister
	Converger Converger
	Runner    Runner
	Interval  time.Duration // defaults to 30s
	Logf      func(format string, a ...any)
	// Now is the clock the expiry check reads. It defaults to time.Now.
	Now func() time.Time
}

// Loop is the reconciler's poll: every Interval it lists deployments and
// schedules a converge for each tracked, pollable one.
//
// It keeps at most one converge in flight or queued per name. A tick that
// arrives while a name already has one queued or running is dropped, not
// queued behind it: the scheduled converge re-resolves the ref when it runs, so
// the newer commit is what gets built. There is never a queue of more than one,
// and a newer commit supersedes a queued older one (docs/07 invariant 3).
//
// Different names converge independently. The work goes through the shared
// Runner, so a name's poll converge waits for any API job on that name and vice
// versa.
type Loop struct {
	store     Lister
	converger Converger
	runner    Runner
	interval  time.Duration
	logf      func(format string, a ...any)
	now       func() time.Time

	mu      sync.Mutex
	pending map[string]bool
}

// NewLoop returns a Loop with defaults applied for Interval, Logf, and Now.
// Store, Converger, and Runner must be non-nil; the daemon always supplies all
// three.
func NewLoop(o LoopOptions) *Loop {
	interval := o.Interval
	if interval <= 0 {
		interval = 30 * time.Second
	}
	logf := o.Logf
	if logf == nil {
		logf = func(string, ...any) {}
	}
	now := o.Now
	if now == nil {
		now = time.Now
	}
	return &Loop{
		store:     o.Store,
		converger: o.Converger,
		runner:    o.Runner,
		interval:  interval,
		logf:      logf,
		now:       now,
		pending:   map[string]bool{},
	}
}

// Run polls immediately, then every Interval until ctx is cancelled. It is
// meant to run in its own goroutine; it returns when ctx is done.
func (l *Loop) Run(ctx context.Context) {
	ticker := time.NewTicker(l.interval)
	defer ticker.Stop()

	l.PollOnce(ctx)
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			l.PollOnce(ctx)
		}
	}
}

// PollOnce runs one sweep and returns how many actions it scheduled. A name
// already queued or running is not scheduled again, so the count is the number
// of names that actually started converging or stopping.
//
// An expired temporary deployment is scheduled to stop rather than to converge,
// so the TTL and the poll never fight: once the deadline passes, the deployment
// comes down and stays down (and resumable) even if its ref moved.
func (l *Loop) PollOnce(ctx context.Context) int {
	ds, err := l.store.List()
	if err != nil {
		l.logf("reconcile: poll: list deployments: %v", err)
		return 0
	}
	now := l.now()
	scheduled := 0
	for _, d := range ds {
		if d.Expired(now) {
			if d.State == store.StateStopped {
				continue
			}
			name := d.Name
			if l.schedule(ctx, name, func(ctx context.Context) error {
				return l.converger.StopExpired(ctx, name)
			}) {
				scheduled++
			}
			continue
		}
		if !pollable(d) {
			continue
		}
		name := d.Name
		if l.schedule(ctx, name, func(ctx context.Context) error {
			_, err := l.converger.Converge(ctx, name)
			return err
		}) {
			scheduled++
		}
	}
	return scheduled
}

// schedule starts fn for name unless one is already queued or running, in which
// case it does nothing (the pending one will converge to the newest commit, or
// stop an expired record itself). The pending flag is held from before the
// Runner call to after it returns, so at most one action per name is ever in the
// Runner.
func (l *Loop) schedule(ctx context.Context, name string, fn func(context.Context) error) bool {
	l.mu.Lock()
	if l.pending[name] {
		l.mu.Unlock()
		return false
	}
	l.pending[name] = true
	l.mu.Unlock()

	go func() {
		defer func() {
			l.mu.Lock()
			delete(l.pending, name)
			l.mu.Unlock()
		}()
		err := l.runner.Run(name, func() error {
			return fn(ctx)
		})
		if err != nil && !errors.Is(err, context.Canceled) {
			l.logf("reconcile: poll %s: %v", name, err)
		}
	}()
	return true
}
