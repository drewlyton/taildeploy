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
			args: []string{"build", "repo", "main", "/out"},
			env:  nil,
			want: &command{verb: "build", repo: "repo", ref: "main", dir: "/out", configPath: "./taildeploy.toml"},
		},
		{
			name: "up omits branch",
			args: []string{"up", "repo"},
			env:  nil,
			want: &command{verb: "up", repo: "repo", configPath: "./taildeploy.toml"},
		},
		{
			name: "up default name",
			args: []string{"up", "repo", "feature/x"},
			env:  nil,
			want: &command{verb: "up", repo: "repo", ref: "feature/x", configPath: "./taildeploy.toml"},
		},
		{
			name: "up name flag after positionals",
			args: []string{"up", "repo", "main", "--name", "custom-node"},
			env:  nil,
			want: &command{verb: "up", repo: "repo", ref: "main", name: "custom-node", configPath: "./taildeploy.toml"},
		},
		{
			name: "up name flag equals",
			args: []string{"up", "repo", "main", "--name=custom-node"},
			env:  nil,
			want: &command{verb: "up", repo: "repo", ref: "main", name: "custom-node", configPath: "./taildeploy.toml"},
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
			name: "repo add",
			args: []string{"repo", "add", "app", "https://example.com/app.git"},
			want: &command{verb: "repo", repoSub: "add", repoName: "app", repoURL: "https://example.com/app.git", configPath: "./taildeploy.toml"},
		},
		{
			name: "repo ls",
			args: []string{"repo", "ls"},
			want: &command{verb: "repo", repoSub: "ls", configPath: "./taildeploy.toml"},
		},
		{
			name: "repo rm",
			args: []string{"repo", "rm", "app"},
			want: &command{verb: "repo", repoSub: "rm", repoName: "app", configPath: "./taildeploy.toml"},
		},
		{
			name:    "repo no subcommand",
			args:    []string{"repo"},
			wantErr: true,
		},
		{
			name:    "repo add wrong arity",
			args:    []string{"repo", "add", "app"},
			wantErr: true,
		},
		{
			name:    "repo rm wrong arity",
			args:    []string{"repo", "rm"},
			wantErr: true,
		},
		{
			name:    "repo unknown subcommand",
			args:    []string{"repo", "frob"},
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
			args:    []string{"build", "repo", "main"},
			wantErr: true,
		},
		{
			name:    "up wrong arity",
			args:    []string{"up", "repo", "main", "extra"},
			wantErr: true,
		},
		{
			name:    "up name without value",
			args:    []string{"up", "repo", "main", "--name"},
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

func TestParseArgsHelp(t *testing.T) {
	_, err := parseArgs([]string{"-h"}, func(string) string { return "" })
	if !errors.Is(err, flag.ErrHelp) {
		t.Fatalf("parseArgs(-h) err = %v, want flag.ErrHelp", err)
	}
}
