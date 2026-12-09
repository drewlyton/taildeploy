package config

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// writeFile writes body to a fresh file inside a new temp dir and returns its
// path. Paths come from t.TempDir, so they never contain characters TOML
// quoting would have to escape.
func writeFile(t *testing.T, name, body string, mode os.FileMode) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(p, []byte(body), mode); err != nil {
		t.Fatalf("write %s: %v", p, err)
	}
	return p
}

func keyFile(t *testing.T, mode os.FileMode) string {
	t.Helper()
	return writeFile(t, "authkey", "test-key\n", mode)
}

// loadDoc writes doc to a temp TOML file and Loads it.
func loadDoc(t *testing.T, doc string) (*Config, error) {
	t.Helper()
	return Load(writeFile(t, "taildeploy.toml", doc, 0o644))
}

// mustLoad is loadDoc for a config that must parse and validate.
func mustLoad(t *testing.T, doc string) *Config {
	t.Helper()
	c, err := loadDoc(t, doc)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	return c
}

func TestLoadExample(t *testing.T) {
	stateDir := t.TempDir()
	key := keyFile(t, 0o600)

	doc := fmt.Sprintf(`
listen        = "127.0.0.1:8080"
ui_name       = "taildeploy"
tag           = "tag:preview"
poll_interval = "30s"
state_dir     = %q
auth_key_file = %q
port_block    = 8

[defaults.run]
health = "/healthz"
`, stateDir, key)

	c := mustLoad(t, doc)

	// Top level.
	if c.Listen != "127.0.0.1:8080" {
		t.Errorf("Listen = %q", c.Listen)
	}
	if c.UIName != "taildeploy" {
		t.Errorf("UIName = %q", c.UIName)
	}
	if c.Tag != "tag:preview" {
		t.Errorf("Tag = %q", c.Tag)
	}
	if c.PollInterval != 30*time.Second {
		t.Errorf("PollInterval = %v", c.PollInterval)
	}
	if c.MemoryMax != "2G" || c.CPUQuota != "100%" || c.TasksMax != 256 {
		t.Errorf("scalar defaults = %q %q %d", c.MemoryMax, c.CPUQuota, c.TasksMax)
	}

	// Defaults: the host-wide run health path and the fixed port block; commands
	// belong to the project.
	if c.Defaults.Run.Health != "/healthz" {
		t.Errorf("defaults run health = %q", c.Defaults.Run.Health)
	}
	if c.PortBlock != 8 {
		t.Errorf("PortBlock = %d, want 8", c.PortBlock)
	}
}

func TestLoadDefaults(t *testing.T) {
	stateDir := t.TempDir()
	key := keyFile(t, 0o600)
	doc := fmt.Sprintf(`
state_dir     = %q
auth_key_file = %q
`, stateDir, key)

	c := mustLoad(t, doc)

	if c.Listen != "127.0.0.1:8080" {
		t.Errorf("Listen = %q, want default", c.Listen)
	}
	if c.UIName != "taildeploy" {
		t.Errorf("UIName = %q, want default", c.UIName)
	}
	if c.MemoryMax != "2G" {
		t.Errorf("MemoryMax = %q, want default", c.MemoryMax)
	}
	if c.CPUQuota != "100%" {
		t.Errorf("CPUQuota = %q, want default", c.CPUQuota)
	}
	if c.TasksMax != 256 {
		t.Errorf("TasksMax = %d, want default", c.TasksMax)
	}
	if c.PollInterval != 30*time.Second {
		t.Errorf("PollInterval = %v, want default", c.PollInterval)
	}
	if c.Identity {
		t.Error("Identity = true, want default false")
	}
	if c.PortBlock != DefaultPortBlock {
		t.Errorf("PortBlock = %d, want default %d", c.PortBlock, DefaultPortBlock)
	}
	if c.PortBlockSize() != DefaultPortBlock {
		t.Errorf("PortBlockSize = %d, want default %d", c.PortBlockSize(), DefaultPortBlock)
	}
	if !c.GC.Enabled {
		t.Error("GC.Enabled = false, want default true")
	}
	if c.GC.Interval != time.Hour {
		t.Errorf("GC.Interval = %v, want default 1h", c.GC.Interval)
	}
	if c.GC.MinFree != DefaultGCMinFree {
		t.Errorf("GC.MinFree = %d, want default %d", c.GC.MinFree, DefaultGCMinFree)
	}
}

func TestLoadGC(t *testing.T) {
	stateDir := t.TempDir()
	key := keyFile(t, 0o600)
	doc := fmt.Sprintf(`
state_dir     = %q
auth_key_file = %q

[gc]
enabled  = false
interval = "15m"
min_free = "512MiB"
`, stateDir, key)

	c := mustLoad(t, doc)
	if c.GC.Enabled {
		t.Error("GC.Enabled = true, want false")
	}
	if c.GC.Interval != 15*time.Minute {
		t.Errorf("GC.Interval = %v, want 15m", c.GC.Interval)
	}
	if c.GC.MinFree != 512<<20 {
		t.Errorf("GC.MinFree = %d, want %d", c.GC.MinFree, 512<<20)
	}
}

func TestParseBytes(t *testing.T) {
	tests := []struct {
		in      string
		want    int64
		wantErr bool
	}{
		{"1024", 1024, false},
		{"0", 0, false},
		{"1KiB", 1024, false},
		{"1kib", 1024, false},
		{"512MiB", 512 << 20, false},
		{"2GiB", 2 << 30, false},
		{"1KB", 1000, false},
		{"5GB", 5 * 1000 * 1000 * 1000, false},
		{"10B", 10, false},
		{" ", 0, true},
		{"abc", 0, true},
		{"-1", 0, true},
		{"1XB", 0, true},
	}
	for _, tt := range tests {
		got, err := ParseBytes(tt.in)
		if tt.wantErr {
			if err == nil {
				t.Errorf("ParseBytes(%q) = %d, want error", tt.in, got)
			}
			continue
		}
		if err != nil {
			t.Errorf("ParseBytes(%q): %v", tt.in, err)
		} else if got != tt.want {
			t.Errorf("ParseBytes(%q) = %d, want %d", tt.in, got, tt.want)
		}
	}
}

// TestLoadRejectsUnknownKeys pins the strict parse: a leftover [[project]] table or
// a removed build key must fail loudly, naming the key, rather than being
// silently ignored.
func TestLoadRejectsUnknownKeys(t *testing.T) {
	stateDir := t.TempDir()
	key := keyFile(t, 0o600)

	tests := []struct {
		name string
		doc  string
		want string
	}{
		{
			"leftover project table",
			fmt.Sprintf("state_dir = %q\nauth_key_file = %q\n\n[[project]]\nname = \"app\"\nurl = \"example.com:a/app.git\"\n", stateDir, key),
			"project",
		},
		{
			"build has no host default",
			fmt.Sprintf("state_dir = %q\nauth_key_file = %q\n\n[defaults.build]\ncommand = [\"npm\", \"ci\"]\n", stateDir, key),
			"defaults.build",
		},
		{
			"command has no host default",
			fmt.Sprintf("state_dir = %q\nauth_key_file = %q\n\n[defaults.run]\ncommand = [\"npm\", \"ci\"]\n", stateDir, key),
			"command",
		},
		{
			"port count has no host default",
			fmt.Sprintf("state_dir = %q\nauth_key_file = %q\n\n[defaults.run]\nports = 1\n", stateDir, key),
			"ports",
		},
		{
			"unknown top-level key",
			fmt.Sprintf("state_dir = %q\nauth_key_file = %q\nbanana = 1\n", stateDir, key),
			"banana",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := loadDoc(t, tc.doc)
			if err == nil {
				t.Fatalf("Load() = nil, want an error naming %q", tc.want)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("Load() error = %q, want naming %q", err, tc.want)
			}
		})
	}
}

func TestHTTPPort(t *testing.T) {
	stateDir := t.TempDir()
	key := keyFile(t, 0o600)

	tests := []struct {
		name     string
		listen   string // empty omits the key
		httpPort string // empty omits the key
		want     int
		wantErr  string
	}{
		{"default from default listen", "", "", 8080, ""},
		{"default from listen port", "127.0.0.1:9999", "", 9999, ""},
		{"explicit http_port wins", "127.0.0.1:8080", "7000", 7000, ""},
		{"listen without port", "127.0.0.1", "", 0, "listen"},
		{"listen with non-numeric port", "127.0.0.1:http", "", 0, "listen"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var b strings.Builder
			fmt.Fprintf(&b, "state_dir = %q\nauth_key_file = %q\n", stateDir, key)
			if tc.listen != "" {
				fmt.Fprintf(&b, "listen = %q\n", tc.listen)
			}
			if tc.httpPort != "" {
				fmt.Fprintf(&b, "http_port = %s\n", tc.httpPort)
			}

			c, err := loadDoc(t, b.String())
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("Load() error = %v, want naming %q", err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("Load() unexpected error: %v", err)
			}
			if c.HTTPPort != tc.want {
				t.Fatalf("HTTPPort = %d, want %d", c.HTTPPort, tc.want)
			}
		})
	}
}

func TestPollIntervalParsing(t *testing.T) {
	stateDir := t.TempDir()
	key := keyFile(t, 0o600)
	doc := fmt.Sprintf(`
state_dir     = %q
auth_key_file = %q
poll_interval = "7m30s"
`, stateDir, key)

	c := mustLoad(t, doc)
	if c.PollInterval != 7*time.Minute+30*time.Second {
		t.Errorf("PollInterval = %v", c.PollInterval)
	}

	bad := fmt.Sprintf(`
state_dir     = %q
auth_key_file = %q
poll_interval = "soon"
`, stateDir, key)
	if _, err := loadDoc(t, bad); err == nil || !strings.Contains(err.Error(), "poll_interval") {
		t.Errorf("invalid poll_interval error = %v, want naming poll_interval", err)
	}
}

func TestValidateErrors(t *testing.T) {
	// validBase returns a config that validates, so each test can break
	// exactly one rule and assert the resulting error names that rule's key.
	validBase := func(t *testing.T) *Config {
		t.Helper()
		return &Config{
			StateDir:    t.TempDir(),
			AuthKeyFile: keyFile(t, 0o600),
			GC:          GCConfig{Enabled: true, Interval: time.Hour},
			Defaults: struct {
				Run Run
			}{},
		}
	}

	tests := []struct {
		name string
		mut  func(t *testing.T, c *Config)
		want string
	}{
		{
			"missing state_dir",
			func(_ *testing.T, c *Config) { c.StateDir = "" },
			"state_dir",
		},
		{
			"missing auth_key_file",
			func(_ *testing.T, c *Config) { c.AuthKeyFile = "" },
			"auth_key_file",
		},
		{
			"auth_key_file does not exist",
			func(_ *testing.T, c *Config) { c.AuthKeyFile = "/nonexistent/taildeploy/authkey" },
			"auth_key_file",
		},
		{
			"auth_key_file wrong mode",
			func(t *testing.T, c *Config) { c.AuthKeyFile = keyFile(t, 0o644) },
			"0600",
		},
		{
			"non-positive gc.interval",
			func(_ *testing.T, c *Config) { c.GC.Interval = 0 },
			"gc.interval",
		},
		{
			"negative gc.min_free",
			func(_ *testing.T, c *Config) { c.GC.MinFree = -1 },
			"gc.min_free",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			c := validBase(t)
			tc.mut(t, c)
			err := c.Validate()
			if err == nil {
				t.Fatal("Validate() = nil, want error")
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("Validate() error = %q, want containing %q", err, tc.want)
			}
		})
	}
}

func TestStateDirUnwritable(t *testing.T) {
	// state_dir pointing at a regular file cannot be created or written,
	// regardless of whether the test runs as root.
	blocker := writeFile(t, "not-a-dir", "x", 0o644)
	doc := fmt.Sprintf(`
state_dir     = %q
auth_key_file = %q
`, blocker, keyFile(t, 0o600))

	_, err := loadDoc(t, doc)
	if err == nil || !strings.Contains(err.Error(), "state_dir") {
		t.Fatalf("Load() error = %v, want naming state_dir", err)
	}
}

func equalStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
