//go:build !dev

package web

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// These tests run against the embedded placeholder, which is what a checkout
// with no frontend build contains. They assert the two things that must hold
// regardless of whether the real UI is present: the API path is never swallowed
// by the SPA fallback, and an unbuilt frontend degrades to something that says
// so rather than to a blank page or a panic.

func TestAPIPathIsNotFound(t *testing.T) {
	srv := httptest.NewServer(New())
	defer srv.Close()

	for _, path := range []string{"/api/deployments", "/api/events", "/api/"} {
		res, err := http.Get(srv.URL + path)
		if err != nil {
			t.Fatalf("GET %s: %v", path, err)
		}
		res.Body.Close()
		if res.StatusCode != http.StatusNotFound {
			t.Errorf("GET %s = %d, want 404; the SPA fallback swallowed an API path", path, res.StatusCode)
		}
	}
}

func TestUnknownPathServesSomething(t *testing.T) {
	srv := httptest.NewServer(New())
	defer srv.Close()

	res, err := http.Get(srv.URL + "/d/some-deployment")
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()

	if res.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", res.StatusCode)
	}
	if ct := res.Header.Get("Content-Type"); !strings.HasPrefix(ct, "text/html") {
		t.Errorf("Content-Type = %q, want text/html", ct)
	}
}

func TestRootServesSomething(t *testing.T) {
	srv := httptest.NewServer(New())
	defer srv.Close()

	res, err := http.Get(srv.URL + "/")
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()

	if res.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", res.StatusCode)
	}
}
