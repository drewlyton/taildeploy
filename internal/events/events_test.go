package events

import (
	"encoding/json"
	"fmt"
	"sync"
	"testing"
	"time"
)

// recvOrFatal receives one event, failing the test if none arrives promptly.
func recvOrFatal(t *testing.T, ch <-chan Event) Event {
	t.Helper()
	select {
	case e, ok := <-ch:
		if !ok {
			t.Fatal("channel closed before an event arrived")
		}
		return e
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for an event")
		return Event{}
	}
}

// assertClosed drains any buffered values and fails unless ch is closed.
func assertClosed(t *testing.T, ch <-chan Event) {
	t.Helper()
	for {
		select {
		case _, ok := <-ch:
			if !ok {
				return
			}
		case <-time.After(5 * time.Second):
			t.Fatal("channel not closed")
			return
		}
	}
}

func TestTransitionAndRemovedDeliver(t *testing.T) {
	h := NewHub()
	ch, cancel := h.Subscribe()
	defer cancel()

	at := time.Date(2024, 5, 6, 7, 8, 9, 0, time.UTC)
	h.Transition("app", "live", "https://tail.example/app", "abc123", at)
	h.Removed("app")

	first := recvOrFatal(t, ch)
	if first.Type != "transition" {
		t.Fatalf("first.Type = %q, want %q", first.Type, "transition")
	}
	tr := first.Transition
	if tr == nil {
		t.Fatal("first.Transition is nil")
	}
	if tr.Name != "app" || tr.State != "live" || tr.URL != "https://tail.example/app" ||
		tr.Commit != "abc123" || !tr.At.Equal(at) {
		t.Fatalf("unexpected transition: %+v", tr)
	}

	second := recvOrFatal(t, ch)
	if second.Type != "removed" || second.RemovedName != "app" {
		t.Fatalf("unexpected removed event: %+v", second)
	}
	if second.Transition != nil {
		t.Fatalf("removed event carries a Transition: %+v", second.Transition)
	}
}

// The wire format serializes Transition directly, so the field names are part
// of the frozen contract.
func TestTransitionJSONTags(t *testing.T) {
	at := time.Date(2024, 5, 6, 7, 8, 9, 0, time.UTC)
	tr := Transition{Name: "n", State: "live", URL: "u", Commit: "c", At: at}
	data, err := json.Marshal(tr)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var m map[string]any
	if err := json.Unmarshal(data, &m); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	for _, field := range []string{"name", "state", "url", "commit", "at"} {
		if _, ok := m[field]; !ok {
			t.Fatalf("missing field %q in %s", field, data)
		}
	}
}

// A subscriber that never drains has a bounded buffer; the publisher must drop
// (close) it rather than block, while a subscriber that keeps draining still
// receives every event.
func TestSlowSubscriberDroppedOthersReceive(t *testing.T) {
	h := NewHub()
	slow, _ := h.Subscribe()
	fast, _ := h.Subscribe()

	n := bufferSize * 2
	var received int
	for i := 0; i < n; i++ {
		h.Transition(fmt.Sprintf("app-%d", i), "live", "", "", time.Time{})
		// fast drains as fast as the publisher produces, so it never fills;
		// slow never drains and so must be dropped once its buffer is full.
		select {
		case e := <-fast:
			if e.Type != "transition" {
				t.Fatalf("unexpected event type %q", e.Type)
			}
			received++
		default:
			t.Fatalf("fast subscriber missed event %d", i)
		}
	}

	assertClosed(t, slow)

	if received != n {
		t.Fatalf("fast received %d events, want %d", received, n)
	}
}

// Publishing must never block: even with a subscriber whose buffer is full and
// which never drains, a burst of publishes completes.
func TestPublishNeverBlocks(t *testing.T) {
	h := NewHub()
	h.Subscribe() // never drained

	done := make(chan struct{})
	go func() {
		for i := 0; i < 1000; i++ {
			h.Transition("app", "live", "", "", time.Time{})
		}
		close(done)
	}()

	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("publish blocked behind a full subscriber")
	}
}

func TestCloseClosesAll(t *testing.T) {
	h := NewHub()
	c1, _ := h.Subscribe()
	c2, _ := h.Subscribe()

	h.Transition("app", "live", "", "", time.Time{})
	h.Close()

	assertClosed(t, c1)
	assertClosed(t, c2)

	// Close is idempotent.
	h.Close()
}

// Publish after Close must be a no-op and must not panic.
func TestPublishAfterClose(t *testing.T) {
	h := NewHub()
	ch, _ := h.Subscribe()
	h.Close()
	assertClosed(t, ch)

	h.Transition("a", "live", "", "", time.Now())
	h.Removed("a")

	// A subscriber created after Close sees an already-closed stream.
	late, _ := h.Subscribe()
	assertClosed(t, late)
}

func TestCancelRemovesOneSubscriber(t *testing.T) {
	h := NewHub()
	c1, cancel1 := h.Subscribe()
	c2, _ := h.Subscribe()

	cancel1()
	cancel1() // idempotent

	assertClosed(t, c1)

	// c2 is untouched and still receives.
	h.Transition("app", "live", "", "", time.Time{})
	if e := recvOrFatal(t, c2); e.Type != "transition" {
		t.Fatalf("got type %q, want %q", e.Type, "transition")
	}
}

// Concurrent publish, subscribe/cancel churn, and Close must be race-free.
func TestConcurrentPublishClose(t *testing.T) {
	h := NewHub()
	var wg sync.WaitGroup

	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 100; j++ {
				h.Transition("app", "live", "", "", time.Now())
				h.Removed("app")
			}
		}()
	}

	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 50; j++ {
				_, cancel := h.Subscribe()
				cancel()
			}
		}()
	}

	wg.Add(1)
	go func() {
		defer wg.Done()
		h.Close()
	}()

	wg.Wait()
}
