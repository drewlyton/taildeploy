# Handoff

A self-contained brief for building this from nothing. If you have the
repository, read [00-status.md](00-status.md) and [01-plan.md](01-plan.md)
instead — this file exists so the project can be handed to an agent that has no
context at all.

## What it is

A single Go binary that runs on one Linux box and publishes applications to a
Tailscale tailnet. The operator points it at a git repository and a ref; it
builds the app, runs it as a local process on an allocated port, and fronts that
port with its own tailnet node so the app is reachable at
`https://<name>.<tailnet>.ts.net`. It keeps deployments rebuilt as the ref moves,
and it ships a web UI so this can be done from a browser.

It is not a PaaS and it does no ingress work. The tailnet already supplies the
hostname, the TLS certificate, the reverse proxy, and the access control list.
The job is a build, a process, and a node.

## The one rule

**A deployment's only job is to be a local port. The node is always the same.**

Everything that can be published on a tailnet — a preview, an internal service,
a database, something already running — reduces to *something listening on a
stable loopback port, fronted by a `tssp` node*. Everything below the port may
differ; nothing above it does. If you find yourself special-casing how a
deployment is served anywhere above the port, the abstractions are wrong.

## Environment

Assume, and verify at startup:

- Linux with systemd, `systemd --user` functional, and **`Linger=yes`** for the
  service user. Without it, user units die at logout and do not start at boot.
  Verify it and refuse to run rather than appear healthy.
- `tssp` (v0.4.0+) and `git` on `PATH`; Go and Node on the build machine.
- A tailnet with **MagicDNS and HTTPS certificates both enabled.** If either is
  off, `tssp` silently falls back to plain HTTP on port 80 — detect that and
  report it rather than shipping a deployment whose URL is not `https`.
- A reusable auth key that may register nodes, in a file, mode `0600`.
- **No container runtime is installed and none will be.** Do not require one.

The tailnet ACL is the operator's concern. Assume access to a deployment's tag
is already granted.

## What to build

One binary, three surfaces:

1. `taildeploy serve` — the daemon. Reads config, reconciles, serves the API and
   the UI.
2. `taildeploy build|up|down|ls|open|project|serve` — the CLI. `up`, `down`, and
   `open` drive the same code path the API uses (`internal/deploy` and
   `internal/reconcile`), not the API itself.
3. A React application at the daemon's own node: pick a project and a branch, set
   the build/start commands, environment, and ephemeral flag, click Deploy,
   watch it reach live, click the URL.

## One kind: a process on an allocated port

A deployment is an optional build, a run command on an allocated port block,
and a node fronting port 0 of that block. A create request carries its own
build/run, falling back to the project's in `projects.json` (there is no host
command default; `[defaults.run]` supplies only the health path, and the port
block is host-wide); the effective values and the project URL are persisted in
the record and a
redeploy reads them back. The create must resolve to a non-empty `run.command`,
and the API refuses to write a project without one, or it is rejected. There is
no `kind` field: `static` and `external` are out of v1.

## The rules that must not be broken

These are the load-bearing decisions. Full rationale is in
[09-decisions.md](09-decisions.md).

**The node is created once and is never touched by a rebuild.** The port block
is allocated once per deployment and reused by every release. A rebuild stops
and starts the *application* on the same ports. This is what keeps URLs stable;
if the port moved, the node would have to be re-pointed, which means restarting
it, which risks the URL.

**Never predict the URL.** Control may append a counter to a name collision,
silently changing it. Read what the node reports, persist it, use it everywhere,
and never reconstruct it.

**Startup order is load-bearing:** allocate the port block; start the node; wait
up to 30s for it to report ready; **if it never does, fail the deployment and
start nothing else** — a bad auth key must never produce a half-started
deployment; persist the URL; start the application with `PUBLIC_URL` set; probe
readiness; mark live.

**Build before swap.** A failed build must never take down a working
deployment. Leave the running release alone and mark the deployment failed.

**Use systemd; do not write a supervisor.** Cgroup limits, journald logs,
restart policy, and lifetime are all free and already verified working. If you
find yourself writing a backoff loop or a log rotation, stop.

**Use `--authkey-file`, never `--authkey`.** The key must not appear in argv, in
a unit file, or in anything `systemctl status` prints.

**Secrets live in files referenced by `EnvironmentFile=` at `0600`.** Never in
config, never in a unit file, never in `ExecStart` — all three are visible to
every user on the box.

**`run.command` is an argv array, not a shell string.** Expand `${PORT0…}`,
`${DATA}`, and `${PUBLIC_URL}` when generating the unit so `ExecStart` is
literal, with no shell between systemd and the application.

**Start `tssp` with flags, never its stdin contract.** Under systemd stdin is
not a pipe so flags are correct, but anything that pipes into it would take the
other path.

**Poll; do not build a webhook receiver.** A tailnet host cannot receive an
inbound webhook. `git ls-remote` on an interval is the only mechanism that works
everywhere.

**Reconcile; do not pipeline.** Ask what is true now and act on it. Nothing may
depend on a notification arriving.

## The reconciler's invariants

Each was bought with a race in a previous implementation of this shape. Full
text in [07-reconciler.md](07-reconciler.md).

1. Build before swap; a failed build never stops a working release.
2. Terminal states (`failed`, `stopped`) are authoritative and never overwritten.
3. One in-flight release per deployment; a newer commit supersedes a queued older one.
4. Builds are keyed by commit and complete only when an atomic `.built` marker exists.
5. Re-read the record under the lock before every state write.
6. The log path must not hold the lifecycle lock, or a `Stop` waiting on the
   process's output deadlocks against it.
7. Recover on start: mark anything not actually active as stopped, and start
   everything that should be running.

## Repository layout

```
cmd/taildeploy/       CLI and daemon entry point
internal/config/      TOML host settings and host-wide run scalars
internal/projects/       the project list (projects.json): add, get, list, remove
internal/spec/        shared Build/Run value types and their merge
internal/naming/      project + branch -> node name
internal/git/         ref resolution; depth-1 fetch of one ref into a work tree
internal/build/       build command -> release, atomic marker
internal/ports/       a stable contiguous block per deployment
internal/fsutil/      the one atomic file write and writable-dir check
internal/units/       transient systemd unit control, readiness probe, listener discovery; injectable
internal/nodes/       node lifecycle and journal reading
internal/store/       deployment records (build/run/ephemeral included)
internal/lockfile/    the advisory file lock the state stores share
internal/deploy/      the one creation receiver (request -> building record)
internal/reconcile/   desired commit vs live, on a poll
internal/events/      the best-effort SSE fan-out hub
internal/jobs/        the per-name serialized job runner
internal/api/         HTTP JSON + SSE
internal/web/         embedded SPA, plus the dev proxy
web/                  the React application
hack/spike/           a shell harness that brings up a deployment with no
                      taildeploy code, as executable evidence
```

## Node naming

The name is the URL, so it must be deterministic and label-safe.

```
slug(s):            lowercase; keep [a-z0-9]; every run of anything else becomes one "-";
                    trim leading and trailing "-"; return "" if nothing survives
normalize_ref(r):   strip a leading refs/heads/, refs/tags/, or refs/remotes/
default_branch():   git ls-remote --symref <url> HEAD (the only way to learn HEAD without a clone)
name(project, branch): if branch is the default branch -> slug(project)
                    else -> slug(project) + "-" + slug(normalize_ref(branch))
                    if empty -> "taildeploy"
                    if over 63 chars -> trim to 55, trim trailing "-",
                                        append "-" + first 7 hex chars of sha256(project + "\0" + normalize_ref(branch))
```

On the default branch the name is the project alone, so the common case gets the
short URL; a custom branch gets `<project>-<branch>`. Two projects whose slugs collide
on their default branch are refused by the store's name check.

Validated against 4893 real branch names: zero collisions, longest result
exactly 63 characters. Write table tests covering truncation and two long refs
sharing a long prefix staying distinct.

## The UI

Vite + React + TypeScript, embedded in the Go binary. Full specification in
[06-ui.md](06-ui.md); the essentials:

- Three routes: a live deployments list, a create screen with project and branch
  pickers (plus build/start commands and an ephemeral toggle), and a detail
  screen with the URL, state, actions, and logs.
- **`go build ./...` and `go test ./...` must work with no Node installed.** Use
  a committed placeholder in `web/dist` plus a `//go:build !dev` /
  `//go:build dev` split in `internal/web`, so the frontend build is a
  prerequisite for shipping but never for compiling or testing.
- The URL is the object of value: selecting it, copying it, and opening it must
  each be one gesture, visible without scrolling.
- Live updates from `GET /api/events`. **Events are a notification,
  `/api/deployments` is the truth** — a client may treat any event as "refetch
  now" and be correct, and must converge if it misses events entirely.
- A failed deployment must answer three questions on screen, because there are
  three ways to fail: the build failed, the node never came up (usually a bad
  auth key), or the application never became ready.
- The component library is in scope by decision: a hand-written shadcn/ui subset
  over Radix primitives (see [09-decisions.md](09-decisions.md) and
  [06-ui.md](06-ui.md)). Keep it to hand-written components; add no data-table,
  form, or date library.

## Do not build

Containers or images. A process supervisor, restart policy, log capture, or log
viewer. Ingress, DNS, TLS certificates, or authentication. Many nodes in one
process. Webhooks. Path-based routing. Build caching or build-time optimisation.
A database. Multi-host.

## Acceptance

- `go build ./...`, `go test ./...`, and `go vet ./...` pass, with no Node
  installed.
- A `process` deployment comes up and serves over the tailnet at a stable
  `https://` URL.
- Pushing a new commit to a tracked ref rebuilds the deployment and **the URL
  does not change.**
- A failed build leaves the previous release running and marks the deployment
  failed.
- Restarting the daemon does not change any URL.
- The browser flow works end to end: pick a project and a branch, click Deploy, watch
  it reach live, click the URL, land on the running application.
- Reaching a deployment's URL from a **second device** is verified by hand. It
  cannot be verified from the host running the node and cannot be verified in
  CI; do not build a fake for it, and say that you verified it.

## Build order

`internal/config`, `internal/naming`, `internal/git`, `internal/build`,
`internal/ports`, `internal/store` first — all testable with nothing installed.
Then `internal/units` and `internal/nodes`, to get one `process` deployment up
from a CLI command. Then the API, then the reconciler, then the UI. There is no
second kind to build; `static` and `external` are out of v1.

With no tailnet to test against, fake `internal/nodes` and drive a real
deployment against `python3 -m http.server` as the application. That exercises
everything except `tssp` itself.
