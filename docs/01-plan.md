# Plan

Seven phases. Each phase that is in scope has an exit criterion that can be
demonstrated, not asserted. Do not start a phase before the one it depends on is
demonstrable. Phase 5 is out of scope in v1 (see below).

---

## Phase 0 — Foundations

Pure code. No systemd, no tailnet, no Node, no network. Everything here is
unit-testable on any machine.

| Task | Package | Notes |
|---|---|---|
| Node naming | `internal/naming` | **Done.** Validated against 4893 real branch names. |
| Config parsing and validation | `internal/config` | TOML host settings; build/run defaults; strict parse. |
| Project list | `internal/projects` | `projects.json`: names, URLs, per-project overrides. |
| Port allocation | `internal/ports` | A contiguous block per deployment, stable across releases, persisted to `<state>/ports.json`. |
| Deployment store | `internal/store` | One JSON record per deployment. Atomic writes. Terminal states authoritative. |
| Git | `internal/git` | `ls-remote` ref resolution; a shallow fetch of one ref into a kept working tree. |
| Build | `internal/build` | Run the build command in the checkout, produce a release, write an atomic `.built` marker. |

**Exit:** a CLI command that takes a project, a ref, and a target directory, and
produces a built release on disk with a marker, with tests passing and nothing
installed beyond `git` and Go.

---

## Phase 1 — Runtime

The whole architectural bet. One `process` deployment, end to end, from a CLI.

| Task | Package | Notes |
|---|---|---|
| Transient unit control | `internal/units` | `systemd-run` transient units, start/stop, `is-active`, readiness probe, listener discovery. Behind an injectable interface. |
| Node lifecycle | `internal/nodes` | Start the node unit, read `ready:` and `tags:` from the journal once, persist the URL, expose status. |
| Orchestration | `cmd/taildeploy` | The startup order in [03-runtime.md](03-runtime.md): allocate, node, read URL, app, probe, live. |
| Port probing | `internal/units` | TCP accept on `PORT0`, or the health path if configured, with a timeout. |

**Exit:** `taildeploy up <project> <ref>` brings up a real application on a real
tailnet at a `https://` URL, and `taildeploy down <name>` takes it away. Restart
the daemon; the URL is unchanged.

---

## Phase 2 — API

| Task | Package | Notes |
|---|---|---|
| JSON endpoints | `internal/api` | See [05-api.md](05-api.md). |
| SSE event stream | `internal/api` | `GET /api/events`. Every state transition published. |
| Log streaming | `internal/api` | `journalctl -f` piped to SSE. |
| The daemon's own node | `cmd/taildeploy` | The daemon is itself a node, so the API and UI are on the tailnet and the ACL gates them. |

**Exit:** the whole system is drivable with `curl`, including watching a
deployment move through its states live.

---

## Phase 3 — Reconciler

| Task | Package | Notes |
|---|---|---|
| Poll loop | `internal/reconcile` | `git ls-remote` per tracked ref on `poll_interval`. |
| Build-then-swap | `internal/reconcile` | Build first; never take down a working release for a failed build. |
| Per-deployment serialization | `internal/reconcile` | One in-flight release per deployment; a newer commit supersedes a queued older one. |
| Crash recovery | `internal/reconcile` | On daemon start, mark anything inactive as stopped and start what should be running. |

**Exit:** push a commit to a tracked ref and the deployment rebuilds and swaps
without the URL changing. Kill the daemon mid-build and nothing is corrupted.

---

## Phase 4 — UI

| Task | Notes |
|---|---|
| Vite + React + TypeScript scaffold | See [06-ui.md](06-ui.md). |
| Embedding and the dev proxy | `internal/web` with `//go:build !dev` and `//go:build dev`. |
| Deployments list | Live, via SSE. |
| Create deployment | Project and branch pickers, build/start commands, ephemeral toggle. Must handle thousands of branches. |
| Deployment detail | URL, commit, state, actions, build and app logs. |
| Build plumbing | `make web`, `make build`, `make dev`. `go build ./...` must work with no Node present. |

**Exit:** open the daemon's tailnet URL in a browser, pick a project and a branch,
click Deploy, watch it reach live, click the URL it gives you, and land on the
running application. No CLI involved.

---

## Phase 5 — out of scope in v1

v1 has exactly one deployment kind: a process listening on an allocated local
port. `static` (serving a release directory for the daemon) and `external`
(adopting a port something else owns) are not planned, not stubbed, and not
derived. They return only if a real need appears, with an entry in
[09-decisions.md](09-decisions.md).

---

## Phase 6 — Hardening

| Task | Notes |
|---|---|
| Secrets | `EnvironmentFile=` at `0600`. Never in `ExecStart` or a unit file. |
| Persistent units | **Done** — the daemon is an enabled systemd user unit (`taildeploy service install`) and `Recover` re-drives non-temporary deployments at boot. Previews stay transient. See [09-decisions.md](09-decisions.md). |
| TTL | **Done** — an optional per-deployment lifetime in days (default 7); the poll loop stops an expired temporary deployment without deleting it. See [09-decisions.md](09-decisions.md). |
| Release GC | **Done** — a release is deleted only when no deployment record and no build in flight refers to it; a sweep runs at startup and every `gc.interval`, and a build refuses to start below `gc.min_free`. See [09-decisions.md](09-decisions.md). |
| Tag drift | Surface a mismatch between the configured tag and what control applied. |
| Deletion | Establish what actually happens to a node's name when a deployment is deleted, and make the UI honest about it. |

**Exit:** an internal service survives a reboot unattended; a preview does not.

---

## Explicitly out of scope

Do not build these, now or later without a decision recorded in
[09-decisions.md](09-decisions.md):

- containers, images, or any runtime that needs one
- a process supervisor, log rotation, or a log viewer — systemd and journald do it
- ingress, DNS, TLS certificates, or authentication — the tailnet does it
- many nodes in one process
- webhooks
- path-based routing
- build caching or build-time optimisation
- a database
- multi-host
