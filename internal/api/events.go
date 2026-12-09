package api

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"time"

	"github.com/drewlyton/taildeploy/internal/events"
)

// heartBeatInterval matches docs/05-api.md: a comment every 20s so idle
// intermediaries do not close the event stream.
const heartBeatInterval = 20 * time.Second

// handleEvents answers GET /events with a server-sent stream of state
// transitions and removals. It stops when the client disconnects or the write
// fails, and unsubscribes on the way out.
func (a *API) handleEvents(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		a.serveError(w, errors.New("api: response writer does not support flushing"))
		return
	}

	ch, cancel := a.hub.Subscribe()
	defer cancel()

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.WriteHeader(http.StatusOK)

	heartbeat := time.NewTicker(heartBeatInterval)
	defer heartbeat.Stop()

	for {
		select {
		case <-r.Context().Done():
			return
		case <-heartbeat.C:
			if _, err := io.WriteString(w, ": heartbeat\n\n"); err != nil {
				return
			}
			flusher.Flush()
		case e, ok := <-ch:
			if !ok {
				// Dropped by a full buffer, or the hub was closed. Either way
				// this stream is done: events are best-effort and the client
				// must refetch /api/deployments to converge.
				return
			}
			if err := writeSSEEvent(w, e); err != nil {
				return
			}
			flusher.Flush()
		}
	}
}

// writeSSEEvent serializes one event in the frozen wire format:
//
//	event: transition
//	data: {"name":"...","state":"...","url":"...","commit":"...","at":"..."}
//
// or
//
//	event: removed
//	data: {"name":"..."}
//
// The transition's "at" is RFC3339, not time.Time's default RFC3339Nano.
func writeSSEEvent(w io.Writer, e events.Event) error {
	switch e.Type {
	case "transition":
		if e.Transition == nil {
			return nil
		}
		tr := e.Transition
		data, err := json.Marshal(struct {
			Name   string `json:"name"`
			State  string `json:"state"`
			URL    string `json:"url"`
			Commit string `json:"commit"`
			At     string `json:"at"`
		}{
			Name:   tr.Name,
			State:  tr.State,
			URL:    tr.URL,
			Commit: tr.Commit,
			At:     tr.At.UTC().Format(time.RFC3339),
		})
		if err != nil {
			return err
		}
		if _, err := io.WriteString(w, "event: transition\ndata: "+string(data)+"\n\n"); err != nil {
			return err
		}
	case "removed":
		data, err := json.Marshal(map[string]string{"name": e.RemovedName})
		if err != nil {
			return err
		}
		if _, err := io.WriteString(w, "event: removed\ndata: "+string(data)+"\n\n"); err != nil {
			return err
		}
	}
	return nil
}
