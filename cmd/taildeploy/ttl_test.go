package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestParseUpTemporaryFlags(t *testing.T) {
	tests := []struct {
		name     string
		args     []string
		wantTmp  bool
		wantDays int
		wantErr  bool
	}{
		{name: "no flags", args: []string{"up", "project"}},
		{name: "temporary", args: []string{"up", "project", "--temporary"}, wantTmp: true},
		{name: "temporary with days", args: []string{"up", "project", "--temporary", "--days", "3"}, wantTmp: true, wantDays: 3},
		{name: "days equals form", args: []string{"up", "project", "--temporary", "--days=5"}, wantTmp: true, wantDays: 5},
		{name: "flags before positionals", args: []string{"up", "--temporary", "--days=2", "project", "main"}, wantTmp: true, wantDays: 2},
		{name: "days without a value", args: []string{"up", "project", "--days"}, wantErr: true},
		{name: "days not a number", args: []string{"up", "project", "--days", "x"}, wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cmd, err := parseArgs(tt.args, nil)
			if tt.wantErr {
				if err == nil {
					t.Fatalf("parseArgs(%v): want an error", tt.args)
				}
				return
			}
			if err != nil {
				t.Fatalf("parseArgs(%v): %v", tt.args, err)
			}
			if cmd.temporary != tt.wantTmp || cmd.days != tt.wantDays {
				t.Errorf("temporary/days = %v/%d, want %v/%d", cmd.temporary, cmd.days, tt.wantTmp, tt.wantDays)
			}
		})
	}
}

func TestParseResumeAndService(t *testing.T) {
	cmd, err := parseArgs([]string{"resume", "app-main"}, nil)
	if err != nil {
		t.Fatalf("parseArgs(resume): %v", err)
	}
	if cmd.verb != "resume" || cmd.name != "app-main" {
		t.Errorf("resume parsed as %+v", cmd)
	}

	cmd, err = parseArgs([]string{"service", "install"}, nil)
	if err != nil {
		t.Fatalf("parseArgs(service install): %v", err)
	}
	if cmd.verb != "service" || cmd.serviceSub != "install" {
		t.Errorf("service install parsed as %+v", cmd)
	}

	if _, err := parseArgs([]string{"service", "bogus"}, nil); err == nil {
		t.Error("service bogus: want an error")
	}
	if _, err := parseArgs([]string{"resume"}, nil); err == nil {
		t.Error("resume with no name: want an error")
	}
}

func TestRenderDaemonUnit(t *testing.T) {
	unit := renderDaemonUnit("/opt/taildeploy/bin/taildeploy", "/etc/taildeploy.toml")
	for _, want := range []string{
		"ExecStart=/opt/taildeploy/bin/taildeploy -config /etc/taildeploy.toml serve\n",
		"Restart=on-failure\n",
		"WantedBy=default.target\n",
	} {
		if !strings.Contains(unit, want) {
			t.Errorf("unit missing %q:\n%s", want, unit)
		}
	}

	// A path with a space is quoted so systemd keeps it one argument.
	quoted := renderDaemonUnit("/opt/my tools/taildeploy", "/etc/taildeploy.toml")
	if !strings.Contains(quoted, `ExecStart="/opt/my tools/taildeploy" -config /etc/taildeploy.toml serve`) {
		t.Errorf("quoted ExecStart missing:\n%s", quoted)
	}
}

func TestServiceInstallAndUninstall(t *testing.T) {
	var ran [][]string
	var written map[string]string
	ops := serviceOps{
		executable: func() (string, error) { return "/opt/taildeploy", nil },
		unitDir:    func() (string, error) { return t.TempDir(), nil },
		run: func(argv ...string) error {
			ran = append(ran, append([]string(nil), argv...))
			return nil
		},
		writeFile: func(path string, data []byte) error {
			if written == nil {
				written = map[string]string{}
			}
			written[path] = string(data)
			return nil
		},
		remove: os.Remove,
	}

	path, err := ops.install("/etc/taildeploy.toml")
	if err != nil {
		t.Fatalf("install: %v", err)
	}
	if filepath.Base(path) != daemonServiceName {
		t.Errorf("unit path = %q, want basename %q", path, daemonServiceName)
	}
	if got := written[path]; !strings.Contains(got, "/opt/taildeploy -config /etc/taildeploy.toml serve") {
		t.Errorf("written unit = %q", got)
	}
	if len(ran) != 2 || ran[0][2] != "daemon-reload" || ran[1][2] != "enable" {
		t.Errorf("commands = %v, want daemon-reload then enable", ran)
	}

	if err := ops.uninstall(); err != nil {
		t.Fatalf("uninstall: %v", err)
	}
	// The last command must be a daemon-reload after the disable.
	if got := ran[len(ran)-1]; got[2] != "daemon-reload" {
		t.Errorf("last command = %v, want daemon-reload", got)
	}
}
