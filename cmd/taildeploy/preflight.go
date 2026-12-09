package main

import (
	"fmt"
	"os/exec"
	"os/user"
	"path/filepath"
	"strings"

	"github.com/drewlyton/taildeploy/internal/config"
	"github.com/drewlyton/taildeploy/internal/fsutil"
)

// preflight checks the environment a deployment needs before any unit is
// touched. It is a struct of injectable operations so it is testable without
// systemd and without tssp.
type preflight struct {
	currentUser func() (string, error)
	runCommand  func(argv ...string) (string, error)
	lookPath    func(name string) (string, error)
}

// defaultPreflight wires the preflight to the real environment.
func defaultPreflight() preflight {
	return preflight{
		currentUser: func() (string, error) {
			u, err := user.Current()
			if err != nil {
				return "", err
			}
			return u.Username, nil
		},
		runCommand: func(argv ...string) (string, error) {
			cmd := exec.Command(argv[0], argv[1:]...)
			out, err := cmd.CombinedOutput()
			return string(out), err
		},
		lookPath: exec.LookPath,
	}
}

// verify refuses, in order: Linger not enabled for the current user, tssp not
// on PATH, or a node state dir that cannot be written.
func (p preflight) verify(cfg *config.Config) error {
	username, err := p.currentUser()
	if err != nil {
		return fmt.Errorf("preflight: cannot determine current user: %w", err)
	}
	if username == "" {
		return fmt.Errorf("preflight: current user name is empty")
	}

	out, err := p.runCommand("loginctl", "show-user", username, "-p", "Linger")
	if err != nil {
		return fmt.Errorf("preflight: loginctl show-user %s: %w", username, err)
	}
	linger := strings.TrimSpace(out)
	if linger != "Linger=yes" {
		if linger == "" {
			linger = "(no output)"
		}
		return fmt.Errorf("preflight: Linger is not enabled for user %q (loginctl reported %s); run `loginctl enable-linger %s`", username, linger, username)
	}

	if _, err := p.lookPath("tssp"); err != nil {
		return fmt.Errorf("preflight: tssp not found on PATH: %w", err)
	}

	if err := fsutil.WritableDir(filepath.Join(cfg.StateDir, "nodes")); err != nil {
		return fmt.Errorf("preflight: node state dir: %w", err)
	}
	return nil
}
