package main

import (
	"errors"
	"os/exec"
	"strings"
	"testing"

	"github.com/drewlyton/taildeploy/internal/config"
)

func TestPreflightLingerMissingRefuses(t *testing.T) {
	p := preflight{
		currentUser: func() (string, error) { return "alice", nil },
		runCommand: func(argv ...string) (string, error) {
			return "Linger=no\n", nil
		},
		lookPath: func(string) (string, error) { return "/usr/local/bin/tssp", nil },
	}

	err := p.verify(&config.Config{StateDir: t.TempDir()})
	if err == nil {
		t.Fatal("verify succeeded with Linger=no, want refusal")
	}
	if !strings.Contains(err.Error(), "Linger") {
		t.Errorf("err = %q, must name Linger", err)
	}
	if !strings.Contains(err.Error(), "alice") {
		t.Errorf("err = %q, must name the user", err)
	}
}

func TestPreflightLingerCommandFailsRefuses(t *testing.T) {
	p := preflight{
		currentUser: func() (string, error) { return "alice", nil },
		runCommand: func(argv ...string) (string, error) {
			return "", errors.New("loginctl not found")
		},
		lookPath: func(string) (string, error) { return "/usr/local/bin/tssp", nil },
	}

	if err := p.verify(&config.Config{StateDir: t.TempDir()}); err == nil {
		t.Fatal("verify succeeded despite loginctl failure, want refusal")
	}
}

func TestPreflightTsspMissingRefuses(t *testing.T) {
	p := preflight{
		currentUser: func() (string, error) { return "alice", nil },
		runCommand: func(argv ...string) (string, error) {
			return "Linger=yes\n", nil
		},
		lookPath: func(string) (string, error) { return "", exec.ErrNotFound },
	}

	err := p.verify(&config.Config{StateDir: t.TempDir()})
	if err == nil {
		t.Fatal("verify succeeded without tssp, want refusal")
	}
	if !strings.Contains(err.Error(), "tssp") {
		t.Errorf("err = %q, must name tssp", err)
	}
	if !errors.Is(err, exec.ErrNotFound) {
		t.Errorf("err = %v, want to wrap exec.ErrNotFound", err)
	}
}

func TestPreflightOK(t *testing.T) {
	p := preflight{
		currentUser: func() (string, error) { return "alice", nil },
		runCommand: func(argv ...string) (string, error) {
			if argv[0] != "loginctl" {
				t.Fatalf("runCommand argv = %v, want loginctl", argv)
			}
			return "Linger=yes\n", nil
		},
		lookPath: func(string) (string, error) { return "/usr/local/bin/tssp", nil },
	}

	if err := p.verify(&config.Config{StateDir: t.TempDir()}); err != nil {
		t.Fatalf("verify: %v", err)
	}
}

func TestPreflightEmptyUserRefuses(t *testing.T) {
	p := preflight{
		currentUser: func() (string, error) { return "", nil },
		runCommand:  func(argv ...string) (string, error) { return "Linger=yes\n", nil },
		lookPath:    func(string) (string, error) { return "/usr/local/bin/tssp", nil },
	}
	if err := p.verify(&config.Config{StateDir: t.TempDir()}); err == nil {
		t.Fatal("verify succeeded with empty user, want refusal")
	}
}
