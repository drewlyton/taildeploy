# Runtime

Every deployment is two systemd user units: one for the application, one for the
node. Nothing supervises them but systemd.

## What systemd gives us, so that we do not write it

Measured on a stock box; see [10-spikes.md](10-spikes.md).

| Capability | How |
|---|---|
| Memory, CPU, and task limits | `MemoryMax`, `CPUQuota`, `TasksMax` — verified enforced in the kernel's cgroup files |
| Log capture, rotation, tailing | journald; `journalctl -u <unit> -f` |
| Restart on failure | `Restart=on-failure` — verified restarting a failing process every second |
| Lifetime independent of the daemon | units live in `app.slice`, not the daemon's scope |
| Survival across logout and reboot | `Linger=yes` plus persistent unit files (Phase 6; v1 transient units survive logout, not reboot) |

`Linger=yes` is a **prerequisite, not a default.** Without it, user units die at
logout and do not start at boot. The daemon must verify it at startup and refuse
to run rather than appear healthy.

**Do not write** a process supervisor, a restart policy, log capture, log
rotation, or a log viewer. If you find yourself writing a backoff loop for the
application, stop.

## The node unit

One per deployment, created once, never restarted by a rebuild.

Units are transient: `internal/units` creates each with
`systemd-run --user --unit=<name> --collect` and its flags (`--setenv=`,
`--property=`, `--working-directory=`), never by writing a unit file. The blocks
below show the properties of the resulting unit; the transient-vs-persistent
distinction is spelled out at the end of this document.

```
[Unit]
Description=taildeploy node %i

[Service]
Type=simple
Restart=on-failure
RestartSec=2
ExecStart=/usr/local/bin/tssp \
  --serve 127.0.0.1:<PORT0> \
  --hostname <NAME> \
  --state-dir <STATE_DIR>/nodes/<NAME> \
  --authkey-file <AUTH_KEY_FILE> \
  --https auto \
  --tag <TAG>
```

Rules that matter:

- **`--authkey-file`, never `--authkey`.** The key must not appear in argv, in a
  unit file, or in anything `systemctl status` prints.
- **`--state-dir` must persist.** Losing it means a new node, a new URL, and a
  new certificate. Fail loudly if it is not writable.
- **Start tssp with flags, not its stdin JSON contract.** Under systemd stdin is
  not a pipe so flags are correct, but anything that pipes into it would take
  the other path.
- Add `--identity` when the deployment wants the caller's tailnet identity
  injected as headers.
- `--https auto` is correct. If the tailnet is missing MagicDNS or HTTPS
  certificates tssp silently falls back to plain HTTP on port 80 — detect that
  and report it rather than shipping a deployment whose URL is not `https`.

## The application unit

One per deployment.

```
[Unit]
Description=taildeploy app %i

[Service]
Type=simple
WorkingDirectory=<CHECKOUT_DIR>
EnvironmentFile=-<ENV_FILE>
# DATA and every declared env entry are one systemd-run --setenv=NAME=value
# argument; systemd-run reflects them as the unit's Environment= property.
Environment="DATA=<STATE_DIR>/deployments/<NAME>/data"
Environment="<DECLARED_ENV>=<value>"
ExecStart=<argv, fully expanded>

MemoryMax=<memory_max>
CPUQuota=<cpu_quota>
TasksMax=<tasks_max>
Restart=on-failure
RestartSec=2
```

**`run.command` is an argv array, not a shell string.** Expand `${PORT0}` …
`${PORTn-1}`, `${PORT}`, `${DATA}`, `${PUBLIC_URL}`, `${RELEASE}` (the release
root, the parent of the checkout) and `${SRC}` (the checkout) yourself when
generating the unit, writing literal values into `ExecStart`. This means:

- no shell sits between systemd and the application, so signals and the exit
  status are correct and the process tree is one deep
- `systemctl show` displays exactly what runs
- the substituted values are ports, paths, and the public URL — never secrets

Each `run.env` entry is passed as one `systemd-run --setenv=NAME=value`
argument, so the value is used literally: systemd-run performs no specifier
expansion and needs no quoting, and a value containing `"`, `\`, or `%` reaches
the process unchanged. A value containing a control character is refused before
the build, because systemd rejects non-printable environment values.

**Precedence.** The process-derived variables are written first, a declared
`run.env` entry wins over one of the same name, and systemd applies
`EnvironmentFile=` after `Environment=`, so the secrets file still wins at
runtime.

**The application's three requirements.** The process runtime must support all
three, because real services need all of them:

1. a command that must run with the checkout as its working directory
   (`WorkingDirectory=`)
2. a command that requires several ports, addressed individually
   (`PORT0` … `PORTn-1`)
3. a command that needs its public URL at startup (`PUBLIC_URL`)

Exported to the application: `PORT0`…`PORTn-1`, `PORT` (an alias for `PORT0`),
`DATA` (a directory that survives every release), `PUBLIC_URL` (the node's real
URL, read back — see below), `RELEASE` and `SRC` (the release root and the
checkout the command was expanded against), and `PATH` (the daemon's own,
because the systemd user manager starts a unit with a minimal `PATH` that does
not contain the operator's toolchain).

## Startup order

This order is load-bearing. The application may need its public URL at startup,
and only the node knows it.

1. Allocate the port block. Stable, persisted, reused by every release.
2. Start the node unit.
3. Wait up to 30s for the node to report ready.
   **If it never does, fail the deployment and start nothing else.** A bad or
   expired auth key must never produce a half-started deployment.
4. Read the node's URL from the journal and persist it.
5. Start the application unit with `PUBLIC_URL` set to that URL.
6. Probe readiness: a TCP accept on `PORT0`, or a 2xx/3xx from `health` if set.
7. Mark live.

## Reading the node's state

Start with flags, then read the journal once:

```
journalctl --user -u taildeploy-<name>-node -o cat
```

Look for a line beginning `ready: ` (the URL) and one beginning `tags: ` (the
tags control actually applied).

- Do this **once**, at creation, with a timeout. Afterwards use
  `systemctl --user is-active`.
- **Never predict the URL.** Control may append a counter to a name collision,
  silently changing it. Read what the node reports, persist it, use it
  everywhere, never reconstruct it.
- **Compare the applied tags against the configured tag and surface a
  mismatch.** Control drops a refused tag *silently*, which otherwise looks like
  a successful deploy that nobody can reach.

## Transient versus persistent units

v1 has only the first column: every unit is a transient `systemd-run` unit, so
a deployment does not survive a reboot. The second column is the Phase 6 plan
(secrets, persistent services) and is not built.

| | Preview (v1) | Service (planned, not built) |
|---|---|---|
| Created with | `systemd-run --user` | unit file + `systemctl --user enable --now` |
| Survives reboot | no | yes |
| Rationale | previews should not outlive the machine's boot | a service is expected to |

A preview that disappears on reboot is a feature, not a limitation.

## Failure handling

| Event | Response |
|---|---|
| Node unit fails to start, or never reports ready | fail the deployment; do not start the application |
| Node dies after the application is up | restart the **node only**; leave the application alone. Its `DATA` holds state, and restarting it would discard the user's session. |
| Application exits unexpectedly | systemd restarts it (`Restart=on-failure`) |
| Application never becomes ready after a swap | mark the deployment failed; the previous release is already stopped |
| Build fails | leave the running release alone; mark the deployment failed with the build error |

The rule underneath all of these: **never take down something that works to
deploy something that might not.**

## Implementation note

All shelling out — `systemd-run`, `systemctl`, `journalctl`, `git`, `tssp` —
must sit behind an injectable interface so the orchestrator can be tested
without systemd and without a tailnet. `internal/units` and `internal/nodes`
are those seams. This is not optional: it is the difference between a test suite
that runs in CI and one that needs a tailnet.
