// Package events is the single fan-out for deployment state changes.
//
// Reconcile and the API publish every state transition to one Hub; HTTP
// clients subscribe for a best-effort stream of notifications. Events are a
// notification only — /api/deployments is the truth — so publishing never
// blocks and a subscriber that stops draining is dropped rather than holding
// the publisher back.
package events

import (
	"sync"
	"time"
)

// bufferSize is how many events a subscriber may accumulate before it is
// considered too slow and dropped.
const bufferSize = 64

// Transition is one deployment state change.
type Transition struct {
	Name   string    `json:"name"`
	State  string    `json:"state"`
	URL    string    `json:"url"`
	Commit string    `json:"commit"`
	At     time.Time `json:"at"`
}

// Event is a single published notification. Exactly one field is meaningful,
// selected by Type: "transition" carries Transition, "removed" carries the
// removed deployment's name in RemovedName.
type Event struct {
	Type        string
	Transition  *Transition
	RemovedName string
}

// Hub fans events out to subscribers. The zero value is not usable; obtain one
// with NewHub.
type Hub struct {
	mu     sync.Mutex
	subs   map[chan Event]struct{}
	closed bool
}

// NewHub returns a ready Hub.
func NewHub() *Hub {
	return &Hub{subs: make(map[chan Event]struct{})}
}

// Subscribe registers a subscriber and returns its buffered channel plus a
// cancel func. The cancel func is idempotent and removes only this subscriber.
// Subscribing after Close returns an already-closed channel.
func (h *Hub) Subscribe() (<-chan Event, func()) {
	ch := make(chan Event, bufferSize)
	h.mu.Lock()
	if h.closed {
		h.mu.Unlock()
		close(ch)
		return ch, func() {}
	}
	h.subs[ch] = struct{}{}
	h.mu.Unlock()

	return ch, func() {
		h.mu.Lock()
		if _, ok := h.subs[ch]; ok {
			delete(h.subs, ch)
			close(ch)
		}
		h.mu.Unlock()
	}
}

// Transition publishes a state transition.
func (h *Hub) Transition(name, state, url, commit string, at time.Time) {
	h.publish(Event{
		Type: "transition",
		Transition: &Transition{
			Name:   name,
			State:  state,
			URL:    url,
			Commit: commit,
			At:     at,
		},
	})
}

// Removed publishes the removal of a deployment.
func (h *Hub) Removed(name string) {
	h.publish(Event{Type: "removed", RemovedName: name})
}

// Close closes every remaining subscriber channel and makes later publishes
// no-ops. It is safe to call more than once.
func (h *Hub) Close() {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed {
		return
	}
	h.closed = true
	for ch := range h.subs {
		close(ch)
		delete(h.subs, ch)
	}
}

// publish delivers e to every subscriber without blocking. A subscriber whose
// buffer is full has its channel closed and is removed: it missed events and
// must refetch, but it never stalls the publisher.
func (h *Hub) publish(e Event) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed {
		return
	}
	for ch := range h.subs {
		select {
		case ch <- e:
		default:
			close(ch)
			delete(h.subs, ch)
		}
	}
}
