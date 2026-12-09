package units

import (
	"reflect"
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
	// The package-level helpers must agree with the spec methods.
	if got := NodeUnitName("myapp"); got != node {
		t.Errorf("NodeUnitName() = %q, want %q", got, node)
	}
	if got := AppUnitName("myapp"); got != app {
		t.Errorf("AppUnitName() = %q, want %q", got, app)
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

// TestValidateEnv pins the key rule ([A-Za-z_][A-Za-z0-9_]*) and that a value
// systemd cannot carry is rejected. Values that merely contain quotes, a
// backslash, or a percent are accepted: they are passed to systemd-run as a
// single --setenv argument, which performs no expansion and needs no escaping.
func TestValidateEnv(t *testing.T) {
	for _, tc := range []struct {
		name    string
		env     map[string]string
		wantErr bool
	}{
		{"empty", nil, false},
		{"simple", map[string]string{"APP_ENV": "staging"}, false},
		{"underscore and digits", map[string]string{"_A1": "x"}, false},
		{"quote backslash and percent are accepted", map[string]string{"OK": `say "hi" \\ 100%`}, false},
		{"leading digit", map[string]string{"1BAD": "x"}, true},
		{"dash", map[string]string{"BAD-KEY": "x"}, true},
		{"dot", map[string]string{"bad.key": "x"}, true},
		{"space", map[string]string{"BAD KEY": "x"}, true},
		{"empty key", map[string]string{"": "x"}, true},
		{"newline in value", map[string]string{"OK": "a\nb"}, true},
		{"tab in value", map[string]string{"OK": "a\tb"}, true},
		{"del in value", map[string]string{"OK": "a\x7fb"}, true},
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
