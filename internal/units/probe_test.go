package units

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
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
	if err := Probe(context.Background(), port, "", 5*time.Second); err != nil {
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

	if err := Probe(context.Background(), port, "/health", 5*time.Second); err != nil {
		t.Fatalf("Probe: %v", err)
	}
}

func TestProbeHTTPSuccessRedirect(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/", http.StatusFound)
	}))
	defer srv.Close()
	port := portOf(t, srv.URL)

	if err := Probe(context.Background(), port, "/health", 5*time.Second); err != nil {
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

	if err := Probe(context.Background(), port, "health", 5*time.Second); err != nil {
		t.Fatalf("Probe: %v", err)
	}
	if gotPath != "/health" {
		t.Errorf("health path = %q, want %q", gotPath, "/health")
	}
}

func TestProbeTimeoutNoListener(t *testing.T) {
	port := reserveClosedPort(t)
	start := time.Now()
	err := Probe(context.Background(), port, "", 100*time.Millisecond)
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

	err := Probe(context.Background(), port, "/health", 150*time.Millisecond)
	if err == nil {
		t.Fatal("Probe against 500: want error, got nil")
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
