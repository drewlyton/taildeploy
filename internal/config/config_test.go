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

[defaults.build]
command = ["npm", "ci"]
output  = "dist"

[defaults.run]
ports = 1

[[repo]]
name = "dashboard"
url  = "git@github.com:example/dashboard.git"

[[repo]]
name = "kv-service"
url  = "git@github.com:example/kv-service.git"

  [repo.build]
  command = ["go", "build", "-o", "../kv", "./cmd/kv"]
  output  = ""

  [repo.run]
  ports   = 3
  command = ["../kv", "--data=${DATA}"]
  health  = "/healthz"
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

	// Defaults.
	if got := c.Defaults.Build.Command; !equalStrings(got, []string{"npm", "ci"}) {
		t.Errorf("defaults build command = %v", got)
	}
	if c.Defaults.Build.Output != "dist" {
		t.Errorf("defaults build output = %q", c.Defaults.Build.Output)
	}
	if c.Defaults.Run.Ports != 1 {
		t.Errorf("defaults run ports = %d", c.Defaults.Run.Ports)
	}

	// Repos, defaults merged and overrides applied.
	if len(c.Repos) != 2 {
		t.Fatalf("repos = %d, want 2", len(c.Repos))
	}
	dash := c.Repos[0]
	if dash.Name != "dashboard" {
		t.Errorf("repo[0].Name = %q", dash.Name)
	}
	if !equalStrings(dash.Build.Command, []string{"npm", "ci"}) || dash.Build.Output != "dist" {
		t.Errorf("dashboard build = %+v", dash.Build)
	}
	if dash.Run.Ports != 1 {
		t.Errorf("dashboard run ports = %d, want inherited 1", dash.Run.Ports)
	}

	kv := c.Repos[1]
	if kv.Name != "kv-service" {
		t.Errorf("repo[1].Name = %q", kv.Name)
	}
	if !equalStrings(kv.Build.Command, []string{"go", "build", "-o", "../kv", "./cmd/kv"}) {
		t.Errorf("kv build command = %v", kv.Build.Command)
	}
	if kv.Build.Output != "" {
		t.Errorf("kv build output = %q, want explicitly cleared", kv.Build.Output)
	}
	if kv.Run.Ports != 3 {
		t.Errorf("kv run ports = %d, want 3", kv.Run.Ports)
	}
	if !equalStrings(kv.Run.Command, []string{"../kv", "--data=${DATA}"}) {
		t.Errorf("kv run command = %v", kv.Run.Command)
	}
	if kv.Run.Health != "/healthz" {
		t.Errorf("kv run health = %q", kv.Run.Health)
	}

	// Repo lookup.
	if _, ok := c.Repo("kv-service"); !ok {
		t.Error("Repo(kv-service) not found")
	}
	if _, ok := c.Repo("nope"); ok {
		t.Error("Repo(nope) unexpectedly found")
	}
}

func TestLoadDefaults(t *testing.T) {
	stateDir := t.TempDir()
	key := keyFile(t, 0o600)
	doc := fmt.Sprintf(`
state_dir     = %q
auth_key_file = %q

[[repo]]
name = "app"
url  = "git@example.com:a/app.git"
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
	if c.Defaults.Run.Ports != 1 {
		t.Errorf("Defaults.Run.Ports = %d, want default 1", c.Defaults.Run.Ports)
	}

	// The default port count flows through to a repo that sets nothing.
	if len(c.Repos) != 1 {
		t.Fatalf("repos = %d, want 1", len(c.Repos))
	}
	if c.Repos[0].Run.Ports != 1 {
		t.Errorf("repo Run.Ports = %d, want inherited 1", c.Repos[0].Run.Ports)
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

func TestDeriveKind(t *testing.T) {
	tests := []struct {
		name    string
		b       Build
		r       Run
		port    int
		want    Kind
		wantErr string
	}{
		{"process from command", Build{}, Run{Command: []string{"./a"}}, 0, KindProcess, ""},
		{"static from output", Build{Output: "dist"}, Run{}, 0, KindStatic, ""},
		{"external from port", Build{}, Run{}, 8080, KindExternal, ""},
		{"command wins over output", Build{Output: "dist"}, Run{Command: []string{"./f"}}, 0, KindProcess, ""},
		{"output wins over port", Build{Output: "dist"}, Run{}, 8080, KindStatic, ""},
		{"invalid", Build{}, Run{}, 0, "", "cannot derive kind"},
		{"invalid names the subject", Build{}, Run{}, 0, "", `repo "bad"`},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := DeriveKind(tc.b, tc.r, tc.port, fmt.Sprintf("repo %q", "bad"))
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("DeriveKind() error = %v, want containing %q", err, tc.wantErr)
				}
				if got != "" {
					t.Fatalf("DeriveKind() = %q alongside error, want empty", got)
				}
				return
			}
			if err != nil {
				t.Fatalf("DeriveKind() unexpected error: %v", err)
			}
			if got != tc.want {
				t.Fatalf("DeriveKind() = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestRepoKind(t *testing.T) {
	tests := []struct {
		name    string
		repo    Repo
		want    Kind
		wantErr string
	}{
		{"process", Repo{Name: "p", Run: Run{Command: []string{"./p"}}}, KindProcess, ""},
		{"static", Repo{Name: "s", Build: Build{Output: "dist"}}, KindStatic, ""},
		{"invalid names the repo", Repo{Name: "nope"}, "", `repo "nope"`},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := tc.repo.Kind()
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("Kind() error = %v, want containing %q", err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("Kind() unexpected error: %v", err)
			}
			if got != tc.want {
				t.Fatalf("Kind() = %q, want %q", got, tc.want)
			}
		})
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
			Defaults: struct {
				Build Build
				Run   Run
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
