# Status

The living document. Update it whenever work lands.

## Where the work is

**Phase 1 — runtime, done and verified end to end.** One `process` deployment
comes up from the CLI against real systemd: build, a stable port block, a real
`tssp` node whose URL is read back from its journal, the application started
with `PUBLIC_URL`, a readiness probe, and `down`.

The final hop is verified too: a deployment was reached from a **second device**
on the tailnet at its `https://<name>.<tailnet>.ts.net` URL and served the built
page, with the node carrying the tag its auth key carries. [`hack/e2e/run.sh`](../hack/e2e/run.sh)
is the harness; `TAILDEPLOY_E2E_STUB=1` proves everything up to the node without
a tailnet.

## Done

| Thing | State |
|---|---|
| Specification and work plan | `docs/01`–`docs/11`. Settled. |
| Architecture validated end to end | `hack/spike/`, numbers in [10-spikes.md](10-spikes.md). |
| `internal/naming` | Written and tested. 4893 real branch names, zero collisions. |
| `internal/config` | TOML, defaults, per-repo overrides, kind derivation, validation. |
| `internal/store` | Deployment records, atomic writes, terminal-state authority. |
| `internal/ports` | A stable contiguous block per deployment, persisted. |
| `internal/git` | Bare mirror, exact ref resolution, checkout without `.git`. |
| `internal/build` | Build to a release, atomic `.built` marker. |
| `internal/units` | Unit templates, transient systemd control, readiness probe. |
| `internal/nodes` | Node lifecycle; reads the URL and the applied tags from the journal. |
| `internal/reconcile` | The one "make it live" path: build, node, app, probe, live. |
| `cmd/taildeploy` | `build`, `up`, `down`, `ls`, `open`, with a Linger/tssp preflight. |
| `hack/e2e/` | The fixture repo and the driver. Verified: a real node, reached from a second device. Offline mode (stub node) exercises the whole path against real systemd. |
| `internal/web` + `web/` | The embedded SPA and the Vite scaffold. Not yet wired to an API. |

## Not started

In dependency order:

- `internal/api` — JSON and SSE; and `taildeploy serve`, the daemon's own node
- the reconciler poll loop — `git ls-remote` on an interval, build-then-swap,
  crash recovery ([07-reconciler.md](07-reconciler.md))
- `internal/static` — serving a release directory, and the `static` kind
- the `external` kind — adopting a port something else owns
- wiring `web/` to a real API
- secrets, persistent services, TTL, tag drift, honest deletion

## Next three things

1. **`internal/api` and `taildeploy serve`.** The UI is built against the contract
   in [05-api.md](05-api.md) and needs the endpoints to exist.
2. **The poll loop.** Push a commit to a tracked ref and watch it rebuild and
   swap without the URL changing; kill the daemon mid-build and corrupt nothing.
3. **The first real tailnet run.** `hack/e2e/run.sh` with a real auth key, opened
   from a second device.

## Open questions

| Question | Why it matters | Where |
|---|---|---|
| Where do application secrets come from? | Blocks the first *internal service*. `EnvironmentFile=` is wired, but nothing creates the file. | [04-config.md](04-config.md) |
| Should the UI gain a component library? | Affects the frontend dependency budget. | [06-ui.md](06-ui.md) |
| Is a TTL needed in v1? | Previews are ephemeral nodes so control reaps them, but the record and the port block remain. | [01-plan.md](01-plan.md) |

## Known gaps

- **Reachability is verified by hand, from a managed device.** It cannot be
  checked from the host running the node (the host cannot resolve its own node)
  and it cannot be checked in CI. Do not build a fake for it; verify by hand and
  say that you did.
- **Deletion is not prompt.** A stopped node is not logged out, so control holds
  its name for roughly an hour.
- **The build takes minutes per commit** and nothing optimises it. Deliberate;
  see [09-decisions.md](09-decisions.md).
- **`PATH` is captured from the daemon's environment.** Correct for the CLI;
  under a future `serve` daemon it is the service's `PATH`, which the operator
  must configure.
- **The record stores the configured tag, not the one control applied.** An auth
  key that carries a tag produces a node tagged even when the config names none,
  and the record shows `tag: ""`. The mismatch check only fires when a tag is
  configured. This is the Phase 6 "tag drift" task.
- **Journal reads are invocation-scoped for a reason.** Journal history survives
  a stop and start of a unit, so reading the `ready:` line without
  `_SYSTEMD_INVOCATION_ID` once reported a URL for a node that never joined. Do
  not widen that read.
- **`hack/e2e/` and `hack/spike/` must not gain repository-specific values.** Real
  hostnames, clone URLs, and key paths go in `local/`, which is gitignored.
