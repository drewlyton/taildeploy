# Spike harness

A shell harness that stands up the real runtime chain with **no taildeploy code
involved**:

```
tssp node  ->  a local port  ->  an application started with its public URL
                                 already known
```

Two reasons it exists.

**It is evidence.** The design's central claims were validated with it before
any Go was written. The measurements are recorded in
[docs/10-spikes.md](../../docs/10-spikes.md).

**It is the executable specification for unit templates.** `internal/units`
generates systemd units; this harness starts the same processes with the same
flags. When a unit template changes, change this too — otherwise the two drift
and this stops being evidence.

## Running it

```sh
export TAILDEPLOY_AUTH_KEY_FILE=~/.config/taildeploy/authkey   # mode 0600
export TAILDEPLOY_TAG=tag:preview                              # optional

./e2e.sh up                     # a static file server as the application
./e2e.sh up -- <cmd> [args…]    # your own
./e2e.sh status
./e2e.sh down
```

Real hostnames, clone URLs, and key paths belong in `local/`, which is not
committed. See [AGENTS.md](../../AGENTS.md).

## What it proves

| Script | Claim |
|---|---|
| `run-node.sh` | A node comes up under systemd from flags alone, reports `ready:`, and keeps the same URL when restarted with the same hostname and state directory. |
| `run-app.sh` | An application runs as a plain local process with no tailnet involvement, on a numbered port block, with `PORT0`, `DATA`, and `PUBLIC_URL` in its environment. |
| `e2e.sh` | The startup order works: node first, read the URL back, then start the application with it. |

## Two things it demonstrates the hard way

**Processes started in the background die with the caller.** A backgrounded
process inherits the caller's cgroup, and `setsid`/`nohup` do not escape it —
they detach the session, not the cgroup. Both scripts therefore start their
process with `systemd-run --user`, which puts the unit in `app.slice`
independent of whoever started it.

**`systemctl reset-failed` does not stop a running unit.** `systemd-run` fails
if a unit of the same name is already active, so both scripts stop first.

## Cost of the harness

It is throwaway-grade: no error handling beyond what is needed to fail loudly,
no cleanup of state directories, no tests. It exists to answer questions, not to
be depended on. When `internal/units` and `internal/nodes` exist and are covered
by tests, this harness should be reduced to the two claims the tests cannot make:
that a real node comes up on a real tailnet, and that it is reachable from a
second device.
