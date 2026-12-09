package main

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/drewlyton/taildeploy/internal/config"
	"github.com/drewlyton/taildeploy/internal/nodes"
)

func TestUINodeSpec(t *testing.T) {
	cfg := &config.Config{
		StateDir:    "/tmp/state",
		UIName:      "my-ui",
		HTTPPort:    9001,
		AuthKeyFile: "/tmp/authkey",
		Tag:         "tag:ui",
		Identity:    true,
	}

	got := uiNodeSpec(cfg)
	want := nodes.Spec{
		Deployment:  "ui",
		Name:        "my-ui",
		Port:        9001,
		StateDir:    filepath.Join("/tmp/state", "nodes", "ui"),
		AuthKeyFile: "/tmp/authkey",
		Tag:         "tag:ui",
		Identity:    true,
		Ephemeral:   false,
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("uiNodeSpec(cfg) = %+v, want %+v", got, want)
	}
	if got.Ephemeral {
		t.Errorf("uiNodeSpec Ephemeral = true, want false (stable UI URL)")
	}
}

func TestUINodeSpecDefaultsIdentityOff(t *testing.T) {
	cfg := &config.Config{StateDir: "/state", UIName: "taildeploy", HTTPPort: 8080}
	got := uiNodeSpec(cfg)
	if got.Identity {
		t.Errorf("uiNodeSpec Identity = true, want false")
	}
	if got.Tag != "" {
		t.Errorf("uiNodeSpec Tag = %q, want empty", got.Tag)
	}
	if got.AuthKeyFile != "" {
		t.Errorf("uiNodeSpec AuthKeyFile = %q, want empty", got.AuthKeyFile)
	}
}

func TestBuildMuxRoutes(t *testing.T) {
	// The API handler is a stub that records which paths reach it. The mux is
	// built with web.New() as the fallback, so /api/* must never fall through
	// to the SPA.
	apiHit := false
	var apiPath string
	apiHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		apiHit = true
		apiPath = r.URL.Path
		w.WriteHeader(http.StatusNoContent)
	})

	mux := buildMux(apiHandler)

	// /api/me reaches the API, strip-prefixed to /me.
	req := httptest.NewRequest(http.MethodGet, "/api/me", nil)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if !apiHit {
		t.Fatal("/api/me did not reach the API handler")
	}
	if apiPath != "/me" {
		t.Errorf("/api/me reached API with path %q, want /me (StripPrefix)", apiPath)
	}
	if rec.Code != http.StatusNoContent {
		t.Errorf("/api/me status = %d, want 204", rec.Code)
	}

	// A bare /api still routes (301 -> /api/) because the pattern carries a
	// trailing slash; it must NOT fall through to web.New().
	apiHit = false
	req = httptest.NewRequest(http.MethodGet, "/api", nil)
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if apiHit {
		t.Fatal("/api reached the API handler body; want a redirect to /api/")
	}
	if rec.Code != http.StatusMovedPermanently {
		t.Errorf("/api status = %d, want 301 redirect to /api/", rec.Code)
	}

	// A non-API path must NOT reach the API handler; it goes to the web
	// scaffold, which answers 200 (the placeholder or the SPA).
	apiHit = false
	req = httptest.NewRequest(http.MethodGet, "/healthz-ish", nil)
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if apiHit {
		t.Fatal("/healthz-ish reached the API handler; want web.New()")
	}
	if rec.Code != http.StatusOK {
		t.Errorf("/healthz-ish status = %d, want 200 from web.New()", rec.Code)
	}
}
