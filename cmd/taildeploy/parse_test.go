package main

import (
	"errors"
	"flag"
	"reflect"
	"testing"
)

func TestParseArgsConfigPathAndCommands(t *testing.T) {
	cases := []struct {
		name    string
		args    []string
		env     map[string]string
		want    *command
		wantErr bool
	}{
		{
			name: "config flag before command",
			args: []string{"-config", "/etc/taildeploy.toml", "ls"},
			env:  nil,
			want: &command{verb: "ls", configPath: "/etc/taildeploy.toml"},
		},
		{
			name: "config flag equals form",
			args: []string{"-config=/x.toml", "open", "app-main"},
			env:  nil,
			want: &command{verb: "open", name: "app-main", configPath: "/x.toml"},
		},
		{
			name: "env fallback",
			args: []string{"ls"},
			env:  map[string]string{"TAILDEPLOY_CONFIG": "/env.toml"},
			want: &command{verb: "ls", configPath: "/env.toml"},
		},
		{
			name: "env empty falls back to default",
			args: []string{"ls"},
			env:  map[string]string{"TAILDEPLOY_CONFIG": ""},
			want: &command{verb: "ls", configPath: "./taildeploy.toml"},
		},
		{
			name: "build takes three args",
			args: []string{"build", "project", "main", "/out"},
			env:  nil,
			want: &command{verb: "build", project: "project", ref: "main", dir: "/out", configPath: "./taildeploy.toml"},
		},
		{
			name: "up omits branch",
			args: []string{"up", "project"},
			env:  nil,
			want: &command{verb: "up", project: "project", configPath: "./taildeploy.toml"},
		},
		{
			name: "up default name",
			args: []string{"up", "project", "feature/x"},
			env:  nil,
			want: &command{verb: "up", project: "project", ref: "feature/x", configPath: "./taildeploy.toml"},
		},
		{
			name: "up name flag after positionals",
			args: []string{"up", "project", "main", "--name", "custom-node"},
			env:  nil,
			want: &command{verb: "up", project: "project", ref: "main", name: "custom-node", configPath: "./taildeploy.toml"},
		},
		{
			name: "up name flag equals",
			args: []string{"up", "project", "main", "--name=custom-node"},
			env:  nil,
			want: &command{verb: "up", project: "project", ref: "main", name: "custom-node", configPath: "./taildeploy.toml"},
		},
		{
			name: "up temporary",
			args: []string{"up", "project", "--temporary"},
			env:  nil,
			want: &command{verb: "up", project: "project", temporary: true, configPath: "./taildeploy.toml"},
		},
		{
			name: "up no-temporary",
			args: []string{"up", "project", "--no-temporary"},
			env:  nil,
			want: &command{verb: "up", project: "project", noTemporary: true, configPath: "./taildeploy.toml"},
		},
		{
			name: "up temporary with days",
			args: []string{"up", "project", "--temporary", "--days", "3"},
			env:  nil,
			want: &command{verb: "up", project: "project", temporary: true, days: 3, configPath: "./taildeploy.toml"},
		},
		{
			name: "ls",
			args: []string{"ls"},
			env:  nil,
			want: &command{verb: "ls", configPath: "./taildeploy.toml"},
		},
		{
			name: "down",
			args: []string{"down", "app-main"},
			env:  nil,
			want: &command{verb: "down", name: "app-main", configPath: "./taildeploy.toml"},
		},
		{
			name: "resume",
			args: []string{"resume", "app-main"},
			env:  nil,
			want: &command{verb: "resume", name: "app-main", configPath: "./taildeploy.toml"},
		},
		{
			name: "serve",
			args: []string{"serve"},
			env:  nil,
			want: &command{verb: "serve", configPath: "./taildeploy.toml"},
		},
		{
			name: "serve config flag",
			args: []string{"-config", "/etc/taildeploy.toml", "serve"},
			env:  nil,
			want: &command{verb: "serve", configPath: "/etc/taildeploy.toml"},
		},
		{
			name: "project add",
			args: []string{"project", "add", "app", "https://example.com/app.git"},
			want: &command{verb: "project", projectSub: "add", projectName: "app", repoURL: "https://example.com/app.git", configPath: "./taildeploy.toml"},
		},
		{
			name: "project ls",
			args: []string{"project", "ls"},
			want: &command{verb: "project", projectSub: "ls", configPath: "./taildeploy.toml"},
		},
		{
			name: "project rm",
			args: []string{"project", "rm", "app"},
			want: &command{verb: "project", projectSub: "rm", projectName: "app", configPath: "./taildeploy.toml"},
		},
		{
			name:    "project no subcommand",
			args:    []string{"project"},
			wantErr: true,
		},
		{
			name:    "project add wrong arity",
			args:    []string{"project", "add", "app"},
			wantErr: true,
		},
		{
			name:    "project rm wrong arity",
			args:    []string{"project", "rm"},
			wantErr: true,
		},
		{
			name:    "project unknown subcommand",
			args:    []string{"project", "frob"},
			wantErr: true,
		},
		{
			name:    "serve wrong arity",
			args:    []string{"serve", "extra"},
			wantErr: true,
		},
		{
			name:    "missing command",
			args:    nil,
			wantErr: true,
		},
		{
			name:    "unknown command",
			args:    []string{"frobnicate"},
			wantErr: true,
		},
		{
			name:    "build wrong arity",
			args:    []string{"build", "project", "main"},
			wantErr: true,
		},
		{
			name:    "up wrong arity",
			args:    []string{"up", "project", "main", "extra"},
			wantErr: true,
		},
		{
			name:    "up name without value",
			args:    []string{"up", "project", "main", "--name"},
			wantErr: true,
		},
		{
			name:    "down wrong arity",
			args:    []string{"down"},
			wantErr: true,
		},
		{
			name:    "resume wrong arity",
			args:    []string{"resume"},
			wantErr: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			getenv := func(k string) string {
				if tc.env == nil {
					return ""
				}
				return tc.env[k]
			}
			got, err := parseArgs(tc.args, getenv)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("parseArgs(%v) = %+v, want error", tc.args, got)
				}
				return
			}
			if err != nil {
				t.Fatalf("parseArgs(%v): %v", tc.args, err)
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Errorf("parseArgs(%v) = %+v, want %+v", tc.args, got, tc.want)
			}
		})
	}
}

// TestTemporaryOverride pins the tri-state: neither flag means nil (inherit the
// project's default), and the two flags are explicit opposites, so a project
// that defaults to temporary can be overridden from the CLI.
func TestTemporaryOverride(t *testing.T) {
	boolPtr := func(b bool) *bool { return &b }
	for _, tc := range []struct {
		name string
		cmd  command
		want *bool
	}{
		{"neither flag inherits", command{}, nil},
		{"--temporary is true", command{temporary: true}, boolPtr(true)},
		{"--no-temporary is false", command{noTemporary: true}, boolPtr(false)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.cmd.temporaryOverride(); !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("temporaryOverride() = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestParseArgsHelp(t *testing.T) {
	_, err := parseArgs([]string{"-h"}, func(string) string { return "" })
	if !errors.Is(err, flag.ErrHelp) {
		t.Fatalf("parseArgs(-h) err = %v, want flag.ErrHelp", err)
	}
}
