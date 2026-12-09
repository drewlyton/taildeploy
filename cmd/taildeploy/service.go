package main

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/drewlyton/taildeploy/internal/fsutil"
)

// daemonServiceName is the systemd *user* unit name for the daemon. It is a
// fixed name, not per deployment: the daemon is one process, and it is the unit
// that brings the reconciler (and therefore the persistent deployments) back
// after a reboot.
const daemonServiceName = "taildeploy.service"

// serviceOps is the environment `service install|uninstall` touches, behind
// injectable operations so it is testable without a systemd session.
type serviceOps struct {
	executable func() (string, error)
	unitDir    func() (string, error)
	run        func(argv ...string) error
	writeFile  func(path string, data []byte) error
	remove     func(path string) error
}

// defaultServiceOps wires serviceOps to the real environment.
func defaultServiceOps() serviceOps {
	return serviceOps{
		executable: os.Executable,
		unitDir: func() (string, error) {
			// The user manager reads unit files from $XDG_CONFIG_HOME/systemd/user
			// (os.UserConfigDir is exactly that, with $HOME/.config as the default).
			base, err := os.UserConfigDir()
			if err != nil {
				return "", err
			}
			return filepath.Join(base, "systemd", "user"), nil
		},
		run: func(argv ...string) error {
			cmd := exec.Command(argv[0], argv[1:]...)
			out, err := cmd.CombinedOutput()
			if err != nil {
				return fmt.Errorf("%s: %w: %s", strings.Join(argv, " "), err, strings.TrimSpace(string(out)))
			}
			return nil
		},
		writeFile: fsutil.WriteFileAtomic,
		remove:    os.Remove,
	}
}

// install writes the daemon's user unit, enables it, and returns its path. It
// does not start the unit: if the daemon is already running from a terminal,
// starting it here would collide on the listen address. `systemctl --user start
// taildeploy` starts it now, and systemd starts it at boot because the unit is
// enabled and Linger is on.
func (o serviceOps) install(configPath string) (string, error) {
	exe, err := o.executable()
	if err != nil {
		return "", fmt.Errorf("service install: locate the daemon binary: %w", err)
	}
	// A unit has no shell and no working directory, so a relative -config would
	// resolve against systemd's, not the operator's. Make it absolute.
	absConfig, err := filepath.Abs(configPath)
	if err != nil {
		return "", fmt.Errorf("service install: resolve config path %q: %w", configPath, err)
	}
	dir, err := o.unitDir()
	if err != nil {
		return "", fmt.Errorf("service install: locate the user unit directory: %w", err)
	}
	if err := fsutil.MkdirAll(dir, 0o755); err != nil {
		return "", fmt.Errorf("service install: create %s: %w", dir, err)
	}
	path := filepath.Join(dir, daemonServiceName)
	if err := o.writeFile(path, []byte(renderDaemonUnit(exe, absConfig))); err != nil {
		return "", fmt.Errorf("service install: write %s: %w", path, err)
	}
	if err := o.run("systemctl", "--user", "daemon-reload"); err != nil {
		return "", fmt.Errorf("service install: %w", err)
	}
	if err := o.run("systemctl", "--user", "enable", daemonServiceName); err != nil {
		return "", fmt.Errorf("service install: %w", err)
	}
	return path, nil
}

// uninstall stops, disables, and removes the daemon's unit. Stop/disable and
// the removal are best-effort so uninstalling an absent unit is a no-op, then
// daemon-reload is run to drop it from systemd's view.
func (o serviceOps) uninstall() error {
	_ = o.run("systemctl", "--user", "disable", "--now", daemonServiceName)
	if dir, err := o.unitDir(); err == nil {
		_ = o.remove(filepath.Join(dir, daemonServiceName))
	}
	if err := o.run("systemctl", "--user", "daemon-reload"); err != nil {
		return fmt.Errorf("service uninstall: %w", err)
	}
	return nil
}

// renderDaemonUnit is the persistent systemd user unit for `taildeploy serve`.
// It is a user unit (started by the user manager, which Linger keeps running
// after logout and at boot), restarts on failure, and is wanted by
// default.target so `enable` makes it start at boot.
func renderDaemonUnit(execPath, configPath string) string {
	var b strings.Builder
	b.WriteString("[Unit]\n")
	b.WriteString("Description=taildeploy daemon\n")
	b.WriteString("After=network-online.target\n")
	b.WriteString("Wants=network-online.target\n")
	b.WriteString("\n[Service]\n")
	b.WriteString("Type=simple\n")
	fmt.Fprintf(&b, "ExecStart=%s -config %s serve\n", quoteSystemdArg(execPath), quoteSystemdArg(configPath))
	b.WriteString("Restart=on-failure\n")
	b.WriteString("RestartSec=2\n")
	b.WriteString("\n[Install]\n")
	b.WriteString("WantedBy=default.target\n")
	return b.String()
}

// quoteSystemdArg escapes one ExecStart argument per systemd's rules: an
// argument containing whitespace, a quote, or a backslash is wrapped in double
// quotes and any " or \ inside it is backslash-escaped.
func quoteSystemdArg(arg string) string {
	if !strings.ContainsAny(arg, " \t\r\n\v\f\"\\") {
		return arg
	}
	var b strings.Builder
	b.Grow(len(arg) + 2)
	b.WriteByte('"')
	for i := 0; i < len(arg); i++ {
		if arg[i] == '"' || arg[i] == '\\' {
			b.WriteByte('\\')
		}
		b.WriteByte(arg[i])
	}
	b.WriteByte('"')
	return b.String()
}

// runService is the CLI entry for `service install|uninstall`.
func runService(cmd *command, stdout io.Writer) error {
	ops := defaultServiceOps()
	switch cmd.serviceSub {
	case "install":
		path, err := ops.install(cmd.configPath)
		if err != nil {
			return err
		}
		fmt.Fprintf(stdout, "installed %s\n", path)
		fmt.Fprintf(stdout, "start it now with `systemctl --user start %s`; with Linger on, it starts at boot\n", daemonServiceName)
	case "uninstall":
		if err := ops.uninstall(); err != nil {
			return err
		}
		fmt.Fprintf(stdout, "removed %s\n", daemonServiceName)
	}
	return nil
}
