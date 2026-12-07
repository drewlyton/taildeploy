package units

import (
	"context"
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

// Probe waits until the application on 127.0.0.1:port answers. When health is
// empty it dials the port — a successful TCP connection is enough — and
// otherwise GETs the health path and accepts any 2xx or 3xx response. It polls
// until timeout and returns an error if the application never became ready.
func Probe(ctx context.Context, port int, health string, timeout time.Duration) error {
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
