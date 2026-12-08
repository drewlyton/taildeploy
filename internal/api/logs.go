package api

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/drewlyton/taildeploy/internal/store"
	"github.com/drewlyton/taildeploy/internal/units"
)

// buildLogPollInterval is how often the build-log tailer checks for new bytes.
const buildLogPollInterval = 200 * time.Millisecond

// handleLogs answers GET /deployments/{name}/logs. It reads the record once
// via store.Get (a plain read, no lock) and then streams either journald
// (stream=app, via the units seam) or the build log file (stream=build),
// directly. It never acquires the store lock and never takes a job slot.
func (a *API) handleLogs(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()

	stream := q.Get("stream")
	if stream == "" {
		stream = "app"
	}
	if stream != "app" && stream != "build" {
		a.serveError(w, errBadRequestf("stream must be \"app\" or \"build\""))
		return
	}

	follow := false
	switch q.Get("follow") {
	case "1", "true":
		follow = true
	}

	tail := 200
	if tq := q.Get("tail"); tq != "" {
		n, err := strconv.Atoi(tq)
		if err != nil || n < 0 {
			a.serveError(w, errBadRequestf("tail must be a non-negative integer"))
			return
		}
		tail = n
	}

	name := r.PathValue("name")
	rec, err := a.store.Get(name)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			a.serveError(w, errNotFoundf("no deployment named %q", name))
			return
		}
		a.serveError(w, err)
		return
	}

	switch stream {
	case "app":
		a.streamAppLogs(w, r, name, tail, follow)
	case "build":
		a.streamBuildLogs(w, r, rec, tail, follow)
	}
}

// streamAppLogs handles stream=app: a plain text tail via units.Journal, or a
// follow via units.Follow. The request's context already cancels on client
// disconnect, which in turn kills the journalctl child.
//
// The current-invocation read (Journal/Follow) is scope-correct for a running
// unit and wrong for a stopped one: journal history outlives the unit, but the
// invocation filter is by id and a stopped unit has none. So when the unit is
// not running — or a live read produced nothing and it has stopped since — fall
// back to the by-unit read (JournalUnit), the way `journalctl -u <unit>` does.
// This is the application stream only; the node's ready line always uses
// Journal and must stay invocation-scoped (docs/00, "Journal reads are
// invocation-scoped").
func (a *API) streamAppLogs(w http.ResponseWriter, r *http.Request, name string, tail int, follow bool) {
	appUnit := units.AppSpec{Deployment: name}.UnitName()
	if !follow {
		lines, err := a.appLogLines(r.Context(), appUnit, tail)
		if err != nil {
			a.serveError(w, err)
			return
		}
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		for _, line := range lines {
			fmt.Fprintln(w, line)
		}
		return
	}

	flusher, ok := w.(http.Flusher)
	if !ok {
		a.serveError(w, errors.New("api: response writer does not support flushing"))
		return
	}

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.WriteHeader(http.StatusOK)

	seen := 0
	err := a.units.Follow(r.Context(), appUnit, tail, func(line string) error {
		seen++
		if _, werr := io.WriteString(w, "data: "+line+"\n\n"); werr != nil {
			return werr
		}
		flusher.Flush()
		return nil
	})
	if err != nil {
		// Headers are already sent; the stream has ended. The real reason is
		// the client gone or the unit stopping — not something a status code
		// can still express.
		if !errors.Is(err, context.Canceled) {
			a.logf("api: logs: %s app follow ended: %v", name, err)
		}
		return
	}
	if seen > 0 {
		return
	}
	// Follow produced nothing. That is a unit with no current invocation (it is
	// not running) or one that stopped in the window; replay its last output by
	// unit name and end the stream, the way a tail of a stopped unit should.
	lines, lerr := a.appLogLines(r.Context(), appUnit, tail)
	if lerr != nil {
		a.logf("api: logs: %s app follow fallback: %v", name, lerr)
		return
	}
	for _, line := range lines {
		if _, werr := io.WriteString(w, "data: "+line+"\n\n"); werr != nil {
			return
		}
		flusher.Flush()
	}
}

// appLogLines returns the application log lines to show. It reads the current
// invocation first — the only correct read while the unit is running — and
// falls back to the by-unit read when that yields nothing and the unit is not
// running. A running unit that simply has not logged yet returns nothing, never
// a previous run's output.
func (a *API) appLogLines(ctx context.Context, unit string, tail int) ([]string, error) {
	lines, err := a.units.Journal(ctx, unit, tail)
	if err != nil {
		return nil, err
	}
	if len(lines) > 0 {
		return lines, nil
	}
	active, aerr := a.units.Active(ctx, unit)
	if aerr != nil || active {
		return lines, nil
	}
	return a.units.JournalUnit(ctx, unit, tail)
}

// streamBuildLogs handles stream=build: the build output at
// <BuildsDir>/<repo>/<commit>/build.log. A missing file is an empty body, not
// an error (the build may not have started or may have produced nothing).
func (a *API) streamBuildLogs(w http.ResponseWriter, r *http.Request, rec store.Deployment, tail int, follow bool) {
	path := filepath.Join(a.buildsDir, rec.Repo, rec.Commit, "build.log")

	if !follow {
		lines, err := tailFileLines(path, tail)
		if err != nil {
			// Only genuinely missing files are routine; anything else is a
			// read error worth surfacing to the operator, not the client.
			if !errors.Is(err, os.ErrNotExist) {
				a.logf("api: logs: read build log %s: %v", path, err)
			}
			lines = nil
		}
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		for _, line := range lines {
			fmt.Fprintln(w, line)
		}
		return
	}

	flusher, ok := w.(http.Flusher)
	if !ok {
		a.serveError(w, errors.New("api: response writer does not support flushing"))
		return
	}

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.WriteHeader(http.StatusOK)

	err := followBuildLog(r.Context(), path, func(line string) error {
		if _, werr := io.WriteString(w, "data: "+line+"\n\n"); werr != nil {
			return werr
		}
		flusher.Flush()
		return nil
	}, buildLogPollInterval)
	if err != nil && !errors.Is(err, context.Canceled) {
		a.logf("api: logs: %s build follow ended: %v", rec.Name, err)
	}
}

// tailFileLines returns the last n complete lines of path, or nil when the
// file does not exist. n <= 0 means no lines.
func tailFileLines(path string, n int) ([]string, error) {
	if n <= 0 {
		return nil, nil
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1<<20), 1<<20)

	// Keep the trailing window of n lines.
	ring := make([]string, 0, n)
	for sc.Scan() {
		ring = append(ring, sc.Text())
		if len(ring) > n {
			ring = ring[len(ring)-n:]
		}
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	return ring, nil
}

// followBuildLog tails a growing file: it opens/reopens the file, remembers
// the byte offset, and on each poll emits only the bytes appended since the
// last read, as complete lines. When the file does not exist yet it simply
// waits (a build may not have started). A truncated file (a fresh build over
// the same commit) restarts at the top. emit's error stops the tail.
func followBuildLog(ctx context.Context, path string, emit func(line string) error, interval time.Duration) error {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	var offset int64
	var partial string

	for {
		if err := readBuildChunk(path, &offset, &partial, emit); err != nil {
			return err
		}
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
		}
	}
}

// readBuildChunk reads every byte appended to path since *offset, splitting on
// newlines and emitting complete lines. A missing file (or one that vanished
// mid-stat) is not an error; the caller waits a tick and retries.
func readBuildChunk(path string, offset *int64, partial *string, emit func(string) error) error {
	f, err := os.Open(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	defer f.Close()

	st, err := f.Stat()
	if err != nil {
		return nil
	}
	if st.Size() < *offset {
		*offset = 0
		*partial = ""
	}

	if _, err := f.Seek(*offset, io.SeekStart); err != nil {
		return err
	}

	buf := make([]byte, 32*1024)
	for {
		n, rerr := f.Read(buf)
		if n > 0 {
			*partial += string(buf[:n])
			*offset += int64(n)
			for {
				idx := strings.IndexByte(*partial, '\n')
				if idx < 0 {
					break
				}
				line := (*partial)[:idx]
				*partial = (*partial)[idx+1:]
				if err := emit(line); err != nil {
					return err
				}
			}
		}
		if rerr != nil {
			break // EOF (or a real error); end this poll
		}
	}
	return nil
}
