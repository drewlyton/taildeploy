package units

import (
	"context"
	"fmt"
	"os/exec"
	"strconv"
	"strings"
)

// systemdManager is the real Manager: it shells out to systemd-run, systemctl,
// and journalctl for the calling user's systemd instance.
type systemdManager struct{}

// NewSystemd returns the real Manager backed by systemd. Tests use a fake
// Manager instead; nothing here needs to run to keep the suite green.
func NewSystemd() Manager { return &systemdManager{} }

// RunNode starts the node as a transient unit, exactly the command line the
// spike harness proves works: systemd-run --user --unit=<name> --collect
// <tssp> <node flags>. A running unit of the same name makes systemd-run fail
// and reset-failed alone does not stop it, so both are cleared first.
func (m *systemdManager) RunNode(ctx context.Context, s NodeSpec) error {
	tssp, err := exec.LookPath("tssp")
	if err != nil {
		return fmt.Errorf("units: tssp not found on PATH: %w", err)
	}
	argv := append([]string{tssp}, systemdNodeArgs(s)...)
	m.stopAndReset(ctx, s.UnitName())
	return m.runTransient(ctx, s.UnitName(), nodeRunOptions(), argv)
}

// nodeRunOptions returns the systemd-run options for the node unit. It exists to
// match hack/spike/run-node.sh, the executable specification for this command
// line, which sets TSSP_VERBOSE=1 before reading the "ready: " line back from
// the journal — the line internal/nodes depends on.
func nodeRunOptions() []string {
	return []string{"--setenv=TSSP_VERBOSE=1"}
}

// RunApp starts the application as a transient unit with the checkout as its
// working directory and PORTn, PORT, DATA, and PUBLIC_URL in its environment.
func (m *systemdManager) RunApp(ctx context.Context, s AppSpec) error {
	m.stopAndReset(ctx, s.UnitName())
	return m.runTransient(ctx, s.UnitName(), appRunOptions(s), systemdAppArgs(s))
}

// appRunOptions returns the systemd-run options for an application unit that
// are not part of its argv: the working directory, the literal environment,
// and the EnvironmentFile. It is pure so tests can pin it.
//
// EnvFile is passed as `EnvironmentFile=-<path>`: the leading dash means a
// missing file is not fatal, so a deployment with no secrets needs no file.
// Secrets are only ever read this way — never substituted into an argument,
// because anything in the argv is visible to `systemctl show`.
func appRunOptions(s AppSpec) []string {
	var opts []string
	if s.WorkingDir != "" {
		opts = append(opts, "--working-directory="+s.WorkingDir)
	}
	for _, k := range sortedKeys(s.Env) {
		opts = append(opts, fmt.Sprintf("--setenv=%s=%s", k, s.Env[k]))
	}
	if s.EnvFile != "" {
		opts = append(opts, "--property=EnvironmentFile=-"+s.EnvFile)
	}
	return opts
}

// runTransient runs one systemd-run --user --unit=<unit> --collect invocation.
func (m *systemdManager) runTransient(ctx context.Context, unit string, opts, argv []string) error {
	args := []string{"--user", "--unit=" + unit, "--collect"}
	args = append(args, opts...)
	args = append(args, argv...)

	cmd := exec.CommandContext(ctx, "systemd-run", args...)
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("units: systemd-run --unit=%s: %w: %s", unit, err, strings.TrimSpace(string(out)))
	}
	return nil
}

// stopAndReset clears any unit of the same name before a systemd-run, as the
// spike harness does. It is best-effort: an absent unit is fine.
func (m *systemdManager) stopAndReset(ctx context.Context, unit string) {
	_ = m.Stop(ctx, unit)
	_ = m.Remove(ctx, unit)
}

// Stop stops a unit. It is idempotent: a unit that does not exist is already
// stopped, which is what reconcile.Down needs.
func (m *systemdManager) Stop(ctx context.Context, unit string) error {
	cmd := exec.CommandContext(ctx, "systemctl", "--user", "stop", unit)
	out, err := cmd.CombinedOutput()
	if err == nil {
		return nil
	}
	if notLoaded(string(out)) {
		return nil
	}
	return fmt.Errorf("units: systemctl stop %s: %w: %s", unit, err, strings.TrimSpace(string(out)))
}

// Active reports whether a unit is active. Every other state — inactive,
// failed, activating, unknown — is "not active".
func (m *systemdManager) Active(ctx context.Context, unit string) (bool, error) {
	cmd := exec.CommandContext(ctx, "systemctl", "--user", "is-active", unit)
	out, err := cmd.CombinedOutput()
	state := strings.TrimSpace(string(out))
	if err != nil {
		// is-active exits non-zero for every non-active state; the state it
		// printed is still authoritative. Only an empty result means the
		// command itself failed.
		if state != "" {
			return false, nil
		}
		return false, fmt.Errorf("units: systemctl is-active %s: %w", unit, err)
	}
	return state == "active", nil
}

// Journal returns the most recent lines of a unit's journal, newest last, with
// timestamps and the unit prefix stripped (journalctl -o cat).
//
// It is scoped to the unit's CURRENT invocation. Journal history survives a
// stop and start of the same unit name, so without that scope a readiness read
// would find the "ready: " line of a previous run and report a URL for a node
// that has not joined the tailnet at all. When the invocation id cannot be read
// yet, it returns nothing rather than unrelated history: waiting another poll is
// always correct, and inventing a URL never is.
func (m *systemdManager) Journal(ctx context.Context, unit string, lines int) ([]string, error) {
	id := m.invocationID(ctx, unit)
	if id == "" {
		return nil, nil
	}

	args := []string{"--user", "-u", unit, "-o", "cat", "_SYSTEMD_INVOCATION_ID=" + id}
	if lines > 0 {
		args = append(args, "-n", strconv.Itoa(lines))
	}
	// journalctl exits non-zero when there are no entries or no journal; that
	// is "the unit has not logged yet", not an error. Output is authoritative
	// either way.
	out, _ := exec.CommandContext(ctx, "journalctl", args...).Output()
	text := strings.TrimRight(string(out), "\n")
	if text == "" {
		return nil, nil
	}
	return strings.Split(text, "\n"), nil
}

// invocationID returns the systemd invocation id of a running unit, or "" when
// it cannot be determined (the unit is not loaded yet, or systemctl failed).
func (m *systemdManager) invocationID(ctx context.Context, unit string) string {
	out, err := exec.CommandContext(ctx, "systemctl", "--user", "show", unit, "-p", "InvocationID", "--value").Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

// Remove clears a unit's failed state (systemctl reset-failed). This is the
// cleanup gesture for a transient unit; reset-failed never stops a running one.
func (m *systemdManager) Remove(ctx context.Context, unit string) error {
	cmd := exec.CommandContext(ctx, "systemctl", "--user", "reset-failed", unit)
	out, err := cmd.CombinedOutput()
	if err == nil {
		return nil
	}
	if notLoaded(string(out)) {
		return ErrUnitNotFound
	}
	return fmt.Errorf("units: systemctl reset-failed %s: %w: %s", unit, err, strings.TrimSpace(string(out)))
}

// notLoaded reports whether systemctl's output says the unit is not there.
func notLoaded(out string) bool {
	return strings.Contains(out, "not loaded") ||
		strings.Contains(out, "could not be found") ||
		strings.Contains(out, "No such file")
}
