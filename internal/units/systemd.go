package units

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"os/exec"
	"strconv"
	"strings"
)

// systemdManager is the real Manager: it shells out to systemd-run, systemctl,
// and journalctl for the calling user's systemd instance.
type systemdManager struct {
	// showInvocation, when non-nil, overrides the systemctl call that reads a
	// unit's InvocationID. It is the seam that lets Follow's "no invocation ->
	// no stream" behaviour be tested without systemd.
	showInvocation func(ctx context.Context, unit string) string

	// showCgroup, when non-nil, overrides the systemctl call that reads a
	// unit's MainPID and ControlGroup for Listeners. procRoot and cgroupRoot
	// override the filesystems that read consults. All three are seams for
	// Listeners' tests; production leaves them nil/empty.
	showCgroup func(ctx context.Context, unit string) (mainPID int, cgroup string, err error)
	procRoot   string
	cgroupRoot string
}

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
// Env is refused if it names a variable systemd will not accept.
func (m *systemdManager) RunApp(ctx context.Context, s AppSpec) error {
	if err := ValidateEnv(s.Env); err != nil {
		return fmt.Errorf("units: app %s: %w", s.Deployment, err)
	}
	m.stopAndReset(ctx, s.UnitName())
	return m.runTransient(ctx, s.UnitName(), appRunOptions(s), systemdAppArgs(s))
}

// appRunOptions returns the systemd-run options for an application unit that
// are not part of its argv: the working directory, the literal environment,
// and the EnvironmentFile. It is pure so tests can pin it.
//
// Each variable is one `--setenv=NAME=value` argv element, so the value needs
// no unit-file quoting and is passed exactly as declared: systemd-run does not
// perform specifier expansion on this property (measured), so a value holding
// `%` arrives literally — the same string the persistent template's `%%`
// escaping produces. EnvFile is passed as
// `EnvironmentFile=-<path>`: the leading dash means a missing file is not fatal,
// so a deployment with no secrets needs no file. Secrets are only ever read
// this way — never substituted into an argument, because anything in the argv
// is visible to `systemctl show`. systemd applies an EnvironmentFile after the
// environment, so the file wins at runtime.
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
	_ = m.resetFailed(ctx, unit)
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

// Restart restarts a unit. Unlike Stop, a unit that is not loaded is a real
// failure: there is nothing to restart.
func (m *systemdManager) Restart(ctx context.Context, unit string) error {
	cmd := exec.CommandContext(ctx, "systemctl", "--user", "restart", unit)
	out, err := cmd.CombinedOutput()
	if err == nil {
		return nil
	}
	return fmt.Errorf("units: systemctl restart %s: %w: %s", unit, err, strings.TrimSpace(string(out)))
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
	return m.readJournal(ctx, unit, lines, id)
}

// JournalUnit returns the most recent lines of a unit's journal by unit name,
// with no invocation filter. Journal history survives a stop, a failure, and
// even systemd collecting a --collect transient unit, while the unit's
// InvocationID does not; this is how a stopped deployment's application log is
// still read. It is NOT the read a node's ready line uses: see Journal.
func (m *systemdManager) JournalUnit(ctx context.Context, unit string, lines int) ([]string, error) {
	return m.readJournal(ctx, unit, lines, "")
}

// readJournal runs journalctl -o cat for one unit, optionally scoped to an
// invocation id. An empty invocation id means no _SYSTEMD_INVOCATION_ID filter
// (all invocations). journalctl exits non-zero when there are no entries or no
// journal; that is "the unit has not logged yet", not an error, so the output
// is authoritative either way.
func (m *systemdManager) readJournal(ctx context.Context, unit string, lines int, invocationID string) ([]string, error) {
	out, _ := exec.CommandContext(ctx, "journalctl", journalArgs(unit, invocationID, lines)...).Output()
	text := strings.TrimRight(string(out), "\n")
	if text == "" {
		return nil, nil
	}
	return strings.Split(text, "\n"), nil
}

// journalArgs returns the journalctl argv for one unit's tail. A non-empty
// invocation id scopes the read to that invocation; empty reads by unit name
// across all invocations. -n appears only when a tail was requested. It is pure
// so tests can pin that Journal always filters and JournalUnit never does.
func journalArgs(unit, invocationID string, lines int) []string {
	args := []string{"--user", "-u", unit, "-o", "cat"}
	if invocationID != "" {
		args = append(args, "_SYSTEMD_INVOCATION_ID="+invocationID)
	}
	if lines > 0 {
		args = append(args, "-n", strconv.Itoa(lines))
	}
	return args
}

// Follow streams a unit's journal, scoped to its CURRENT invocation, calling
// sink once per complete line. Up to tail historical lines are replayed first
// (newest last, journalctl's ordering), then -f follows until ctx ends. A unit
// with no invocation id (not running) streams nothing: unrelated history must
// never be emitted. sink errors stop the stream and are returned; ctx
// cancellation returns ctx.Err(); a journalctl that exits on its own after
// producing output is simply the end of the stream, not an error.
func (m *systemdManager) Follow(ctx context.Context, unit string, tail int, sink func(string) error) error {
	id := m.invocationID(ctx, unit)
	if id == "" {
		return nil
	}

	cmd := exec.CommandContext(ctx, "journalctl", followArgs(unit, id, tail)...)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return fmt.Errorf("units: journalctl stdout: %w", err)
	}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("units: journalctl -u %s: %w", unit, err)
	}

	err = streamLines(ctx, stdout, func() { _ = cmd.Process.Kill() }, sink)
	_ = cmd.Wait() // reap; journalctl's exit status is never an error here
	return err
}

// followArgs returns the journalctl argv for following one unit's CURRENT
// invocation: history scoped to the invocation id, newest last, followed to
// EOF. It is pure so tests can pin that the invocation id and -f are always
// present and that -n appears only when a tail was requested.
func followArgs(unit, invocationID string, tail int) []string {
	args := []string{"--user", "-u", unit, "-o", "cat", "_SYSTEMD_INVOCATION_ID=" + invocationID}
	if tail > 0 {
		args = append(args, "-n", strconv.Itoa(tail))
	}
	return append(args, "-f")
}

// streamLines reads complete lines from r, calling sink for each, until the
// stream ends, sink returns an error, or ctx is cancelled. cancel tears down
// the underlying source (kills the journalctl child) whenever streaming stops
// early — on sink error and on ctx cancellation. A clean EOF returns nil; a
// sink error and ctx.Err() are passed through. journalctl's non-zero exit on
// a quiet journal closes the stream cleanly rather than surfacing an error.
func streamLines(ctx context.Context, r io.Reader, cancel func(), sink func(string) error) error {
	done := make(chan error, 1)
	go func() {
		scanner := bufio.NewScanner(r)
		scanner.Buffer(make([]byte, 1<<20), 1<<20) // long log lines up to 1 MiB
		for scanner.Scan() {
			if err := sink(scanner.Text()); err != nil {
				done <- err
				return
			}
		}
		done <- scanner.Err()
	}()

	select {
	case <-ctx.Done():
		cancel()
		<-done
		return ctx.Err()
	case err := <-done:
		if err != nil {
			cancel()
			return err
		}
		// A cancellation can race the natural EOF: the context is done and
		// CommandContext has killed the child, but the scanner already saw a
		// clean close and reported nil. Report the cancellation, not "natural
		// end", so Follow honours its contract either way.
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return nil
	}
}

// invocationID returns the systemd invocation id of a running unit, or "" when
// it cannot be determined (the unit is not loaded yet, or systemctl failed).
func (m *systemdManager) invocationID(ctx context.Context, unit string) string {
	if m.showInvocation != nil {
		return m.showInvocation(ctx, unit)
	}
	out, err := exec.CommandContext(ctx, "systemctl", "--user", "show", unit, "-p", "InvocationID", "--value").Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

// resetFailed clears a unit's failed state (systemctl reset-failed). This is
// the cleanup gesture for a transient unit; reset-failed never stops a running
// one.
func (m *systemdManager) resetFailed(ctx context.Context, unit string) error {
	cmd := exec.CommandContext(ctx, "systemctl", "--user", "reset-failed", unit)
	out, err := cmd.CombinedOutput()
	if err == nil {
		return nil
	}
	if notLoaded(string(out)) {
		return nil
	}
	return fmt.Errorf("units: systemctl reset-failed %s: %w: %s", unit, err, strings.TrimSpace(string(out)))
}

// notLoaded reports whether systemctl's output says the unit is not there.
func notLoaded(out string) bool {
	return strings.Contains(out, "not loaded") ||
		strings.Contains(out, "could not be found") ||
		strings.Contains(out, "No such file")
}
