package units

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"
)

// acceptLoop accepts and closes connections until the listener shuts down,
// keeping a listener reachable without a real server.
func acceptLoop(ln net.Listener) {
	for {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		_ = c.Close()
	}
}

func reserveClosedPort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("reserve port: %v", err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()
	return port
}

func TestProbeTCPSuccessPrompt(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer ln.Close()
	go acceptLoop(ln)

	port := ln.Addr().(*net.TCPAddr).Port
	start := time.Now()
	if err := ProbeWhile(context.Background(), port, "", 5*time.Second, nil); err != nil {
		t.Fatalf("Probe: %v", err)
	}
	if d := time.Since(start); d > time.Second {
		t.Fatalf("Probe succeeded but took %v; want prompt", d)
	}
}

func TestProbeHTTPSuccess(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()
	port := portOf(t, srv.URL)

	if err := ProbeWhile(context.Background(), port, "/health", 5*time.Second, nil); err != nil {
		t.Fatalf("Probe: %v", err)
	}
}

func TestProbeHTTPSuccessRedirect(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/", http.StatusFound)
	}))
	defer srv.Close()
	port := portOf(t, srv.URL)

	if err := ProbeWhile(context.Background(), port, "/health", 5*time.Second, nil); err != nil {
		t.Fatalf("Probe 3xx: %v", err)
	}
}

func TestProbeHealthPathPrependsSlash(t *testing.T) {
	var gotPath string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()
	port := portOf(t, srv.URL)

	if err := ProbeWhile(context.Background(), port, "health", 5*time.Second, nil); err != nil {
		t.Fatalf("Probe: %v", err)
	}
	if gotPath != "/health" {
		t.Errorf("health path = %q, want %q", gotPath, "/health")
	}
}

func TestProbeTimeoutNoListener(t *testing.T) {
	port := reserveClosedPort(t)
	start := time.Now()
	err := ProbeWhile(context.Background(), port, "", 100*time.Millisecond, nil)
	if err == nil {
		t.Fatal("Probe with nothing listening: want error, got nil")
	}
	if d := time.Since(start); d > 2*time.Second {
		t.Fatalf("Probe timed out after %v, want ~timeout", d)
	}
}

func TestProbeTimeoutNon2xx3xx(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()
	port := portOf(t, srv.URL)

	err := ProbeWhile(context.Background(), port, "/health", 150*time.Millisecond, nil)
	if err == nil {
		t.Fatal("Probe against 500: want error, got nil")
	}
}

// TestProbeWhileStopsWhenAliveGoesFalse pins the fail-fast half: once the
// liveness check says the process is gone, the wait ends at once with
// ErrUnitNotRunning instead of polling out the timeout.
func TestProbeWhileStopsWhenAliveGoesFalse(t *testing.T) {
	port := reserveClosedPort(t)
	start := time.Now()
	err := ProbeWhile(context.Background(), port, "", 10*time.Second, func(context.Context) (bool, error) {
		return false, nil
	})
	if !errors.Is(err, ErrUnitNotRunning) {
		t.Fatalf("ProbeWhile() error = %v, want ErrUnitNotRunning", err)
	}
	if d := time.Since(start); d > time.Second {
		t.Fatalf("ProbeWhile waited %v, want it to stop as soon as the unit was gone", d)
	}
}

// TestProbeWhileAliveTrueStillTimesOut pins the other half: an alive process
// that never answers keeps ProbeWhile's ordinary timeout behaviour.
func TestProbeWhileAliveTrueStillTimesOut(t *testing.T) {
	port := reserveClosedPort(t)
	err := ProbeWhile(context.Background(), port, "", 150*time.Millisecond, func(context.Context) (bool, error) {
		return true, nil
	})
	if err == nil {
		t.Fatal("ProbeWhile() = nil, want a timeout")
	}
	if errors.Is(err, ErrUnitNotRunning) {
		t.Fatalf("ProbeWhile() error = %v, want the timeout error, not ErrUnitNotRunning", err)
	}
	if !strings.Contains(err.Error(), "not ready within") {
		t.Fatalf("ProbeWhile() error = %v, want the not-ready message", err)
	}
}

// TestProbeWhileAliveErrorIsIgnored pins that a transient systemctl failure in
// the liveness check never fails an otherwise-healthy start: the wait continues
// and the listener is still found.
func TestProbeWhileAliveErrorIsIgnored(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer ln.Close()
	go acceptLoop(ln)

	port := ln.Addr().(*net.TCPAddr).Port
	if err := ProbeWhile(context.Background(), port, "", 5*time.Second, func(context.Context) (bool, error) {
		return false, errors.New("systemctl hiccup")
	}); err != nil {
		t.Fatalf("ProbeWhile() = %v, want nil when the port answers", err)
	}
}

func portOf(t *testing.T, rawURL string) int {
	t.Helper()
	u, err := url.Parse(rawURL)
	if err != nil {
		t.Fatalf("parse %q: %v", rawURL, err)
	}
	port, err := strconv.Atoi(u.Port())
	if err != nil {
		t.Fatalf("parse port %q: %v", u.Port(), err)
	}
	return port
}
