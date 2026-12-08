package units

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// probeInterval is how often Probe retries while waiting for readiness.
const probeInterval = 250 * time.Millisecond

// ErrUnitNotRunning reports that the application unit stopped while readiness
// was still being waited on. The process that would listen is gone, so further
// waiting cannot make the port answer; ProbeWhile returns at once rather than
// polling out the timeout and reporting only the connection-refused symptom.
var ErrUnitNotRunning = errors.New("application unit is not running")

// Alive reports whether the process behind a probe is still expected to come
// up. ProbeWhile consults it after a failed attempt: (false, nil) ends the wait
// immediately with ErrUnitNotRunning. An error is ignored and the wait
// continues, so a transient systemctl failure never fails a healthy start.
type Alive func(ctx context.Context) (bool, error)

// Probe waits until the application on 127.0.0.1:port answers. When health is
// empty it dials the port — a successful TCP connection is enough — and
// otherwise GETs the health path and accepts any 2xx or 3xx response. It polls
// until timeout and returns an error if the application never became ready.
func Probe(ctx context.Context, port int, health string, timeout time.Duration) error {
	return ProbeWhile(ctx, port, health, timeout, nil)
}

// ProbeWhile is Probe with a liveness check. After every failed attempt it asks
// alive whether the process is still expected to come up; when alive answers
// false the wait ends at once with ErrUnitNotRunning. A nil alive is exactly
// Probe: the wait runs the full timeout and reports the last probe error.
func ProbeWhile(ctx context.Context, port int, health string, timeout time.Duration, alive Alive) error {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	addr := net.JoinHostPort("127.0.0.1", strconv.Itoa(port))
	// A probe accepts any 3xx as ready and must not follow the redirect: the
	// target may loop, and readiness means "the app answered", not "the app
	// walked us somewhere".
	client := &http.Client{
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}

	for {
		var err error
		if health == "" {
			err = probeTCP(ctx, addr)
		} else {
			err = probeHTTP(ctx, client, addr, health)
		}
		if err == nil {
			return nil
		}

		if alive != nil {
			if ok, aerr := alive(ctx); aerr == nil && !ok {
				return fmt.Errorf("%w (last probe: %v)", ErrUnitNotRunning, err)
			}
		}

		select {
		case <-ctx.Done():
			return fmt.Errorf("units: %s not ready within %s: %w", addr, timeout, err)
		case <-time.After(probeInterval):
		}
	}
}

// probeTCP dials the port. The dial is the client half of the accept: if it
// connects, someone is listening.
func probeTCP(ctx context.Context, addr string) error {
	d := net.Dialer{}
	conn, err := d.DialContext(ctx, "tcp", addr)
	if err != nil {
		return err
	}
	_ = conn.Close()
	return nil
}

// probeHTTP GETs the health path and accepts 2xx/3xx. The body is drained so
// the connection can be reused across the poll.
func probeHTTP(ctx context.Context, client *http.Client, addr, health string) error {
	path := health
	if !strings.HasPrefix(path, "/") {
		path = "/" + path
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+addr+path, nil)
	if err != nil {
		return err
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, resp.Body)
	if resp.StatusCode >= 200 && resp.StatusCode < 400 {
		return nil
	}
	return fmt.Errorf("health GET %s returned %s", path, resp.Status)
}
