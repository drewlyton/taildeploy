package units

import (
	"reflect"
	"strings"
	"testing"
)

func TestUnitName(t *testing.T) {
	node := NodeSpec{Deployment: "myapp"}.UnitName()
	app := AppSpec{Deployment: "myapp"}.UnitName()
	if node != "taildeploy-myapp-node" {
		t.Errorf("node UnitName() = %q, want %q", node, "taildeploy-myapp-node")
	}
	if app != "taildeploy-myapp-app" {
		t.Errorf("app UnitName() = %q, want %q", app, "taildeploy-myapp-app")
	}
}

func TestExpandArgs(t *testing.T) {
	for _, tc := range []struct {
		name string
		args []string
		vars map[string]string
		want []string
	}{
		{
			name: "all documented keys",
			args: []string{"${PORT0}", "${PORT}", "${DATA}", "${PUBLIC_URL}", "${RELEASE}", "${SRC}"},
			vars: map[string]string{
				"PORT0":      "8080",
				"PORT":       "8080",
				"DATA":       "/var/lib/taildeploy/data",
				"PUBLIC_URL": "https://x.tail.ts.net",
				"RELEASE":    "/var/lib/taildeploy/builds/app/abc123",
				"SRC":        "/var/lib/taildeploy/builds/app/abc123/src",
			},
			want: []string{"8080", "8080", "/var/lib/taildeploy/data", "https://x.tail.ts.net", "/var/lib/taildeploy/builds/app/abc123", "/var/lib/taildeploy/builds/app/abc123/src"},
		},
		{
			name: "release placeholder names the built artifact",
			args: []string{"${RELEASE}/devcontrol", "--src=${SRC}"},
			vars: map[string]string{"RELEASE": "/b/app/abc", "SRC": "/b/app/abc/src"},
			want: []string{"/b/app/abc/devcontrol", "--src=/b/app/abc/src"},
		},
		{
			name: "multiple ports",
			args: []string{"--a", "${PORT0}", "--b", "${PORT1}"},
			vars: map[string]string{"PORT0": "20000", "PORT1": "20001"},
			want: []string{"--a", "20000", "--b", "20001"},
		},
		{
			name: "unknown placeholder untouched",
			args: []string{"${UNKNOWN}", "${PORT0}${FOO}"},
			vars: map[string]string{"PORT0": "8080"},
			want: []string{"${UNKNOWN}", "8080${FOO}"},
		},
		{
			name: "embedded in a larger string",
			args: []string{"http://127.0.0.1:${PORT0}/health"},
			vars: map[string]string{"PORT0": "8080"},
			want: []string{"http://127.0.0.1:8080/health"},
		},
		{
			name: "PORT does not eat PORT0",
			args: []string{"${PORT}", "${PORT0}"},
			vars: map[string]string{"PORT": "9090", "PORT0": "8080"},
			want: []string{"9090", "8080"},
		},
		{
			name: "empty vars leave args alone",
			args: []string{"${PORT0}", "plain"},
			vars: map[string]string{},
			want: []string{"${PORT0}", "plain"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := ExpandArgs(tc.args, tc.vars); !reflect.DeepEqual(got, tc.want) {
				t.Errorf("ExpandArgs(%v) = %v, want %v", tc.args, got, tc.want)
			}
		})
	}
}

func TestQuote(t *testing.T) {
	for _, tc := range []struct{ in, want string }{
		{"simple", "simple"},
		{"", ""},
		{"has space", `"has space"`},
		{`say "hi"`, `"say \"hi\""`},
		{`a\b`, `"a\\b"`},
		{`both " and \ mixed`, `"both \" and \\ mixed"`},
		{"tab\there", "\"tab\there\""},
		{"already: none", `"already: none"`},
		{"-flag-value", "-flag-value"}, // leading - needs no quoting
	} {
		if got := Quote(tc.in); got != tc.want {
			t.Errorf("Quote(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestSystemdNodeArgs(t *testing.T) {
	full := NodeSpec{
		Deployment:  "myapp",
		Name:        "myapp-main",
		Port:        32100,
		StateDir:    "/var/lib/taildeploy/nodes/myapp-main",
		AuthKeyFile: "/etc/taildeploy/authkey",
		Tag:         "tag:preview",
		Identity:    true,
		Ephemeral:   true,
	}
	wantFull := []string{
		"--serve", "127.0.0.1:32100",
		"--hostname", "myapp-main",
		"--state-dir", "/var/lib/taildeploy/nodes/myapp-main",
		"--authkey-file", "/etc/taildeploy/authkey",
		"--https", "auto",
		"--tag", "tag:preview",
		"--identity",
		"--ephemeral",
	}
	if got := systemdNodeArgs(full); !reflect.DeepEqual(got, wantFull) {
		t.Errorf("systemdNodeArgs(full) =\n%v\nwant\n%v", got, wantFull)
	}

	minimal := NodeSpec{
		Deployment:  "myapp",
		Name:        "myapp-main",
		Port:        32100,
		StateDir:    "/s",
		AuthKeyFile: "/k",
	}
	wantMinimal := []string{
		"--serve", "127.0.0.1:32100",
		"--hostname", "myapp-main",
		"--state-dir", "/s",
		"--authkey-file", "/k",
		"--https", "auto",
		"--ephemeral=false",
	}
	if got := systemdNodeArgs(minimal); !reflect.DeepEqual(got, wantMinimal) {
		t.Errorf("systemdNodeArgs(minimal) =\n%v\nwant\n%v", got, wantMinimal)
	}
}

func TestSystemdAppArgs(t *testing.T) {
	s := AppSpec{
		Args: []string{"serve", "--port", "${PORT0}", "--url", "${PUBLIC_URL}", "--data", "${DATA}", "--keep", "${UNKNOWN}"},
		Env: map[string]string{
			"PORT0":      "8080",
			"PUBLIC_URL": "https://x.tail.ts.net",
			"DATA":       "/d",
		},
	}
	want := []string{"serve", "--port", "8080", "--url", "https://x.tail.ts.net", "--data", "/d", "--keep", "${UNKNOWN}"}
	if got := systemdAppArgs(s); !reflect.DeepEqual(got, want) {
		t.Errorf("systemdAppArgs() =\n%v\nwant\n%v", got, want)
	}
}

func TestRenderNodeUnit(t *testing.T) {
	s := NodeSpec{
		Deployment:  "myapp",
		Name:        "myapp-main",
		Port:        32100,
		StateDir:    "/var/lib/taildeploy/nodes/myapp-main",
		AuthKeyFile: "/etc/taildeploy/authkey",
		Tag:         "tag:preview",
		Identity:    true,
		Ephemeral:   true,
	}
	want := `[Unit]
Description=taildeploy node myapp

[Service]
Type=simple
Restart=on-failure
RestartSec=2
ExecStart=tssp \
  --serve 127.0.0.1:32100 \
  --hostname myapp-main \
  --state-dir /var/lib/taildeploy/nodes/myapp-main \
  --authkey-file /etc/taildeploy/authkey \
  --https auto \
  --tag tag:preview \
  --identity \
  --ephemeral
`
	got, err := RenderNodeUnit(s)
	if err != nil {
		t.Fatalf("RenderNodeUnit: %v", err)
	}
	if got != want {
		t.Errorf("RenderNodeUnit() =\n%s\nwant\n%s", got, want)
	}
}

func TestRenderNodeUnitNoName(t *testing.T) {
	if _, err := RenderNodeUnit(NodeSpec{Deployment: "myapp"}); err == nil {
		t.Fatal("RenderNodeUnit with empty hostname: want error, got nil")
	}
}

func TestRenderAppUnit(t *testing.T) {
	s := AppSpec{
		Deployment: "myapp",
		WorkingDir: "/var/lib/taildeploy/builds/corp/abc/src",
		Args:       []string{"./bin/server", "--port", "${PORT0}", "--url", "${PUBLIC_URL}", "--data", "${DATA}"},
		Env: map[string]string{
			"PORT0":      "32100",
			"PORT":       "32100",
			"DATA":       "/var/lib/taildeploy/deployments/myapp/data",
			"PUBLIC_URL": "https://myapp-main.example.ts.net",
			"APP_ENV":    "staging",
		},
		EnvFile:    "/etc/taildeploy/env/myapp.env",
		MemoryMax:  "512M",
		CPUQuota:   "50%",
		TasksMax:   128,
		Persistent: true,
	}
	want := `[Unit]
Description=taildeploy app myapp

[Service]
Type=simple
WorkingDirectory=/var/lib/taildeploy/builds/corp/abc/src
EnvironmentFile=-/etc/taildeploy/env/myapp.env
Environment="APP_ENV=staging"
Environment="DATA=/var/lib/taildeploy/deployments/myapp/data"
Environment="PORT=32100"
Environment="PORT0=32100"
Environment="PUBLIC_URL=https://myapp-main.example.ts.net"
ExecStart=./bin/server \
  --port 32100 \
  --url https://myapp-main.example.ts.net \
  --data /var/lib/taildeploy/deployments/myapp/data
MemoryMax=512M
CPUQuota=50%
TasksMax=128
Restart=on-failure
RestartSec=2
`
	got, err := RenderAppUnit(s)
	if err != nil {
		t.Fatalf("RenderAppUnit: %v", err)
	}
	if got != want {
		t.Errorf("RenderAppUnit() =\n%s\nwant\n%s", got, want)
	}
}

func TestRenderAppUnitQuotesArgs(t *testing.T) {
	s := AppSpec{
		Deployment: "myapp",
		Args:       []string{"/bin/echo", "hello world", `say "hi"`},
	}
	body, err := RenderAppUnit(s)
	if err != nil {
		t.Fatalf("RenderAppUnit: %v", err)
	}
	wantLine := `ExecStart=/bin/echo \` + "\n" + `  "hello world" \` + "\n" + `  "say \"hi\""`
	if !strings.Contains(body, wantLine) {
		t.Errorf("RenderAppUnit() missing quoted args.\nwant to contain:\n%s\ngot:\n%s", wantLine, body)
	}
}

func TestRenderAppUnitNoCommand(t *testing.T) {
	if _, err := RenderAppUnit(AppSpec{Deployment: "myapp"}); err == nil {
		t.Fatal("RenderAppUnit with no command: want error, got nil")
	}
}

// TestRenderAppUnitEscapesEnv pins the Environment= escaping: a quote and a
// backslash are backslash-escaped, a percent is doubled (Environment= performs
// specifier expansion), and the whole assignment is quoted so a value with
// whitespace stays one assignment.
func TestRenderAppUnitEscapesEnv(t *testing.T) {
	body, err := RenderAppUnit(AppSpec{
		Deployment: "myapp",
		Args:       []string{"/bin/true"},
		Env: map[string]string{
			"QUOTED": `say "hi"`,
			"SLASH":  `a\b`,
			"PCT":    "100%",
			"SPACE":  "two words",
		},
	})
	if err != nil {
		t.Fatalf("RenderAppUnit: %v", err)
	}
	for _, want := range []string{
		`Environment="PCT=100%%"`,
		`Environment="QUOTED=say \"hi\""`,
		`Environment="SLASH=a\\b"`,
		`Environment="SPACE=two words"`,
	} {
		if !strings.Contains(body, want+"\n") {
			t.Errorf("RenderAppUnit() missing %s\ngot:\n%s", want, body)
		}
	}
}

// TestRenderAppUnitInvalidEnvKey pins the render-time guard: a key systemd
// would refuse is an error, not a unit that never loads.
func TestRenderAppUnitInvalidEnvKey(t *testing.T) {
	_, err := RenderAppUnit(AppSpec{
		Deployment: "myapp",
		Args:       []string{"/bin/true"},
		Env:        map[string]string{"1bad": "x"},
	})
	if err == nil {
		t.Fatal("RenderAppUnit with an illegal key: want error, got nil")
	}
}

// TestEscapeEnvironmentValue pins exactly what is escaped and what is refused.
func TestEscapeEnvironmentValue(t *testing.T) {
	for _, tc := range []struct {
		name    string
		value   string
		want    string
		wantErr bool
	}{
		{"plain", "staging", "staging", false},
		{"empty", "", "", false},
		{"spaces", "two words", "two words", false},
		{"double quote", `say "hi"`, `say \"hi\"`, false},
		{"backslash", `a\b`, `a\\b`, false},
		{"percent is doubled", "100%", "100%%", false},
		{"literal dollar is left alone", "$HOME", "$HOME", false},
		{"newline is refused", "a\nb", "", true},
		{"carriage return is refused", "a\rb", "", true},
		{"tab is refused", "a\tb", "", true},
		{"nul is refused", "a\x00b", "", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := EscapeEnvironmentValue(tc.value)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("EscapeEnvironmentValue(%q) = %q, want error", tc.value, got)
				}
				return
			}
			if err != nil {
				t.Fatalf("EscapeEnvironmentValue(%q): %v", tc.value, err)
			}
			if got != tc.want {
				t.Errorf("EscapeEnvironmentValue(%q) = %q, want %q", tc.value, got, tc.want)
			}
		})
	}
}

// TestValidateEnv pins the key rule ([A-Za-z_][A-Za-z0-9_]*) and that a value a
// unit line cannot carry is rejected.
func TestValidateEnv(t *testing.T) {
	for _, tc := range []struct {
		name    string
		env     map[string]string
		wantErr bool
	}{
		{"empty", nil, false},
		{"simple", map[string]string{"APP_ENV": "staging"}, false},
		{"underscore and digits", map[string]string{"_A1": "x"}, false},
		{"leading digit", map[string]string{"1BAD": "x"}, true},
		{"dash", map[string]string{"BAD-KEY": "x"}, true},
		{"dot", map[string]string{"bad.key": "x"}, true},
		{"space", map[string]string{"BAD KEY": "x"}, true},
		{"empty key", map[string]string{"": "x"}, true},
		{"newline in value", map[string]string{"OK": "a\nb"}, true},
		{"legal key before an illegal one still fails", map[string]string{"AAA": "x", "zz-z": "y"}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := ValidateEnv(tc.env)
			if tc.wantErr && err == nil {
				t.Fatalf("ValidateEnv(%v) = nil, want error", tc.env)
			}
			if !tc.wantErr && err != nil {
				t.Fatalf("ValidateEnv(%v): %v", tc.env, err)
			}
		})
	}
}

// TestNodeRunOptionsMatchSpike pins the node's transient systemd-run options to
// hack/spike/run-node.sh, the executable specification for this command line.
func TestNodeRunOptionsMatchSpike(t *testing.T) {
	got := nodeRunOptions()
	want := []string{"--setenv=TSSP_VERBOSE=1"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("nodeRunOptions() = %q, want %q (hack/spike/run-node.sh sets it)", got, want)
	}
}

// TestAppRunOptions pins the systemd-run options for the application unit,
// including that a secret EnvironmentFile is passed as `EnvironmentFile=-path`
// (missing file tolerated) and never as a literal value in the argv.
func TestAppRunOptions(t *testing.T) {
	got := appRunOptions(AppSpec{
		Deployment: "myapp",
		WorkingDir: "/state/builds/app/abc/src",
		Env:        map[string]string{"PORT0": "32100", "DATA": "/state/data", "APP_ENV": "staging"},
		EnvFile:    "/state/deployments/myapp/env",
	})
	want := []string{
		"--working-directory=/state/builds/app/abc/src",
		"--setenv=APP_ENV=staging",
		"--setenv=DATA=/state/data",
		"--setenv=PORT0=32100",
		"--property=EnvironmentFile=-/state/deployments/myapp/env",
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("appRunOptions() = %q, want %q", got, want)
	}

	// No working directory, no env file, no env: no options at all.
	if got := appRunOptions(AppSpec{Deployment: "myapp"}); got != nil {
		t.Errorf("appRunOptions() with an empty spec = %q, want nil", got)
	}
}
