# Status

The living document. Update it whenever work lands.

## Where the work is

**Phase 0 — foundations.** Repository scaffolded, specification written, two
packages done. The design is settled and was validated end to end by a shell
harness before any of this was written.

## Done

| Thing | State |
|---|---|
| Specification and work plan | `docs/01`–`docs/10`. Settled. |
| Architecture validated end to end | A ~200-line shell harness stands up the real chain — a plain process on a port block, fronted by a `tssp` node, reachable at a stable URL. Restored and generalised into [`hack/spike/`](../hack/spike/). Numbers in [10-spikes.md](10-spikes.md). |
| `internal/naming` | **Written and tested.** Validated against 4893 real branch names: zero collisions, longest result exactly 63 characters. Drop-in. |
| `internal/web` | **Written and tested.** Production build embeds the SPA and serves it with a client-side-routing fallback; `-tags dev` reverse-proxies to Vite. Tests pass both with the frontend built and with only the committed placeholder, which is what makes `go test ./...` work with no Node. |
| `web/` React application | **Scaffolded and building.** Vite 8 + React 19 + TypeScript 7 + react-router 7 + TanStack Query 5. Three routes, SSE wiring, typed API client. `npm run build` clean: 306 KB JS, 95 KB gzipped. |
| Repository scaffolding | `Makefile` (`build`, `web`, `test`, `test-race`, `vet`, `dev`), `.gitignore`, `README.md`, `AGENTS.md`. |
| Decisions | [09-decisions.md](09-decisions.md). All settled. |

## Not started

In dependency order:

- `internal/config` — TOML, defaults, per-repo overrides, kind derivation
- `internal/ports` — a stable contiguous block per deployment, persisted
- `internal/store` — deployment records on disk
- `internal/git` — bare mirror, ref resolution, checkout at commit
- `internal/build` — run the build command, produce an atomic release
- `internal/units` — generate and control systemd user units
- `internal/nodes` — node lifecycle and journal reading
- `cmd/taildeploy` — the daemon and CLI
- `internal/reconcile` — the keep-up-to-date loop
- `internal/api` — JSON and SSE
- `internal/static` — static release serving
- `web/` — the real screens, beyond the scaffold

## Next three things

1. **`internal/config`, `internal/ports`, `internal/store`.** All pure, all
   testable with nothing installed, and they unblock everything else. Kind
   derivation and the port-block stability rule are the two behaviours worth
   testing first.
2. **`internal/units` and `internal/nodes`, then `taildeploy up`.** One
   `process` deployment, end to end, from a CLI command. This is the whole bet;
   everything after it is additive. Write the unit templates against
   [`hack/spike/`](../hack/spike/) — its `run-node.sh` and `run-app.sh` are the
   command lines that are known to work.
3. **`internal/api`.** The UI is built against the contract in
   [05-api.md](05-api.md); it needs the endpoints to exist before the scaffold
   can do anything real.

## Open questions

| Question | Why it matters | Where |
|---|---|---|
| Where do application secrets come from? | Blocks the first *internal service*, not the first preview. Changes the unit template, so settle it before writing `internal/units`. | [04-config.md](04-config.md) |
| Should the UI gain a component library? | Affects the frontend dependency budget. | [06-ui.md](06-ui.md) |
| Is a TTL needed in v1? | Without one, previews accumulate as nodes. They are deletable by hand until then. | [01-plan.md](01-plan.md) |
| Does the deployment detail screen need transition history? | The API exposes created, built, and updated only. A real timeline needs an addition. | [05-api.md](05-api.md) |

## Known gaps

- **Deletion is not prompt.** A stopped node is not logged out, so control holds
  its name for roughly an hour until it reaps the offline node. Confirm the real
  behaviour before the UI promises anything.
- **The build takes minutes per commit** and nothing here optimises it. That is
  deliberate; see [09-decisions.md](09-decisions.md).
- **Reachability is unverified from a machine that does not satisfy device
  posture.** It can only be checked from a managed device, by hand.
- **`hack/spike/` must not gain repository-specific values.** Real hostnames,
  clone URLs, and key paths go in `local/`, which is gitignored.
