# Phase 2 implementation design

The working contract for [Phase 2](01-plan.md): `internal/api` and
`taildeploy serve`, delivered as a system drivable with `curl`. Frozen for
implementation. A deviation from a signature below is a design change and
belongs here, not in a review comment.

> Superseded in part by [09-decisions.md](09-decisions.md), "v1 has one
deployment kind": kind derivation is gone. Kept as the Phase 2 record.

Phase 1's contract ([11-phase1-design.md](11-phase1-design.md)) remains in
force. This document extends it; where the two say different things, this one
wins for Phase 2 work only.

## Scope

In: `internal/api`, `internal/events`, `internal/jobs`, and extensions to
`internal/reconcile`, `internal/units`, `internal/config`, and
`cmd/taildeploy` (`serve`). Mount the existing `internal/web` handler; write no
UI.

Out (do not build): the UI screens (Phase 4), the reconciler poll loop and
crash recovery (Phase 3), `static`/`external` kinds (Phase 5),
secrets/persistent services/TTL (Phase 6).

## The one rule, restated

A deployment's job is a local port. **The daemon's own node obeys the same
rule**: `serve` is a node fronting a loopback port the daemon listens on, and
the same node machinery (`internal/nodes`, `internal/units`) starts it and
reads its URL. There is no second node path.

## Package inventory

| Package | New / extended | Job |
|---|---|---|
| `internal/api` | new | JSON + SSE endpoints; the daemon's HTTP surface |
| `internal/events` | new | the one SSE hub; publish/subscribe, best-effort |
| `internal/jobs` | new | the smallest per-name job runner (async creation) |
| `internal/reconcile` | ext | `Restart`, `Redeploy`, `Delete`, `OnTransition`, build log |
| `internal/units` | ext | `Restart`, `Follow` on the `Manager` seam |
| `internal/config` | ext | `http_port`, used by the daemon's own node |
| `cmd/taildeploy` | ext | `serve`: own node, mux, signals, shutdown |
| `internal/web` | reused | mounted unchanged at the daemon |

Layering is unchanged: below `internal/reconcile`, nothing imports
`internal/config`. `internal/api` imports `internal/config`, `internal/store`,
`internal/ports`, `internal/git`, `internal/reconcile`, `internal/units`,
`internal/nodes` (for the UI node's `nodes.Spec`), `internal/events`, and
`internal/jobs`. No package below the API knows the API exists.

## Design questions, settled

### 1. Async creation

`POST /api/deployments` writes a `building` record and answers `201` **before**
the build starts. `reconcile.Up` stays synchronous; the API runs it in a
goroutine through `internal/jobs`.

> **Post-Phase-2 update.** The creation steps below were unified into one
> receiver, `internal/deploy`. The handler and the CLI both call
> `deploy.Service.Create`, which resolves the branch (default when omitted),
> derives the name, merges the requested `build`/`run` over the repo fallback,
> derives the kind, resolves the commit, allocates the block, and writes the
> record with the effective build/run/ephemeral. `reconcile.Up` then reads those
> from the record. See [09-decisions.md](09-decisions.md) ("One creation
> request; the record carries build and run"). The list below is kept as the
> Phase 2 statement of the synchronous steps.

The create handler does, synchronously (none of it is a build):

1. Validate the body and the repo, derive the kind, refuse non-`process`.
2. Derive or take the name; validate it as a clean label; reject the reserved
   name `ui` (see §3).
3. Resolve the ref (`git.EnsureMirror` + `Mirror.Resolve`) — one `ls-remote`,
   not a build — so an unknown ref is a synchronous `422`.
4. Pre-allocate the port block (`ports.Block`) so "no block available" is a
   synchronous `503` and the `building` record already carries its stable
   block.
5. `store.Put` a `building` record, publish the `building` transition.
6. Answer `201`, then dispatch `jobs.Run(name, fn)` where `fn` calls
   `reconcile.Up`.

`redeploy` is async for the same reason (it rebuilds). Its handler atomically
transitions the record to `building` through `store.Update` with the guard
*inside* `fn`, then dispatches `orch.Redeploy`: the `fn` rejects `stopped` and
`building` (already in flight) before writing `building`, so a concurrent `down`
is never reversed and two redeploys never queue. `force=true` on that `Update`
is what lets a `failed` (terminal) record be retried; the in-`fn` guard is what
keeps it safe. `reconcile.Redeploy` therefore **accepts** `building` (its
normal entry state) and rejects only `stopped`; it reads `repo`/`ref` from the
record and calls `up(forceBuild=true)`. `stop`, `restart`, and `DELETE` are
synchronous: none of them builds.

**Relationship to Phase 3.** Phase 3's invariant 3 is "one in-flight release
per deployment; a newer commit supersedes a queued older one". Phase 2's
runner is deliberately smaller: it serializes per name (one at a time, FIFO).
Supersession is not implemented, and none is needed yet, because the mutating
endpoints `409` on a conflicting in-flight state (`building`) before ever
enqueuing — there is never a queue. When the poll loop lands, the per-name
slot here is where a newer commit replaces a queued one; `internal/reconcile`
takes over serialization and the runner shrinks to dispatch.

### 2. The event broadcaster

One hub, `internal/events`. Every state transition is published; the contract
is **events are a notification, `/api/deployments` is the truth**. A client
that misses events must converge by refetching.

- `Publish` is non-blocking. A subscriber with a full buffer is dropped (its
  channel is closed) rather than blocking the publisher.
- `reconcile` does not import `events`. It takes a plain
  `OnTransition func(store.Deployment)` callback and calls it once after every
  successful state write (`starting`, `live`, `failed`, `stopped`). `cmd`
  wires the callback to `hub.Transition(...)`.
- The API publishes `building` (it writes that record itself) and `removed`
  (DELETE) directly, because neither is a state reconcile writes.

### 3. The daemon's own node

`serve` starts one node exactly the way a deployment does, through
`internal/nodes`:

```go
nodes.Spec{
    Deployment:  "ui",                                        // reserved
    Name:        cfg.UIName,                                  // --hostname
    Port:        cfg.HTTPPort,                                // fronts the daemon
    StateDir:    filepath.Join(cfg.StateDir, "nodes", "ui"),
    AuthKeyFile: cfg.AuthKeyFile,
    Tag:         cfg.Tag,
    Identity:    cfg.Identity,
    Ephemeral:   false,                                       // stable UI URL
}
```

- `nodes.Up` starts the unit, reads `ready:` from the journal once (scoped to
  the current invocation), and returns the URL. `serve` keeps it in memory for
  logging; the URL stays stable across restarts because the node state dir
  `nodes/ui` and the hostname `ui_name` are stable.
- Unit name `taildeploy-ui-node`. `ui` is reserved: `config.Validate` rejects
  a service named `ui`, and the API rejects a deployment named `ui`, so the
  UI node's unit name cannot collide with a deployment's.
- `http_port` is added to config (§Frozen interfaces). It defaults to the port
  in `listen`. The daemon binds HTTP to `listen`; the node fronts `http_port`.
  `listen` is loopback only; if an operator sets `http_port` to a port the
  daemon is not bound to, that is their error and is not papered over.
- The preflight (`Linger`, `tssp` on PATH, `nodes/` writable) runs in `serve`
  exactly as in `up`.

### 4. Log streaming

Two sources, two paths, neither holding a lifecycle lock:

- **`stream=app`** → `journalctl --user -u taildeploy-<name>-app -o cat
  _SYSTEMD_INVOCATION_ID=<id> [-n <tail>] [-f]`, via `units.Follow`. Scoped to
  the current invocation, exactly like `units.Journal`; do not widen it. When
  the invocation ends (stop/restart), the follow ends; the client reconnects.
- **`stream=build`** → the build's output, written by `reconcile` to
  `<buildsDir>/<repo>/<commit>/build.log` (the deterministic path
  `build.Spec.Log` already supports). The API tails that file. Builds are not
  systemd units, so they have no journal; a file is the honest source.

The log path takes **no store lock and no per-name job slot**. It reads
journald or a file. That is what makes docs/07 invariant 6 hold: a `Stop`
waiting on process output can never deadlock behind a log reader, and a log
reader can never block a lifecycle write.

### 5. Identity

`GET /api/me` reads `Tailscale-User-Login` and `Tailscale-User-Name` **only
when `cfg.Identity` is true**. When it is false it answers
`{"login":"","name":"","authenticated":false}` without touching the headers,
because the node strips client-supplied copies only when it was started with
`--identity` — reading them otherwise lets any peer forge a login.

When identity is on, mutating handlers record the caller (a structured log
line) and record nothing when it is off. The response shape always carries all
three fields.

### 6. Shutdown

`serve` installs SIGINT/SIGTERM handlers:

- `http.Server.Shutdown(ctx)` drains in-flight requests (including SSE
  connections, which are closed when the hub closes).
- The daemon's own node unit is stopped (`nodes.Down` on the UI spec) so the
  tailnet does not hold a stale entry fronting a dead port. Its state dir is
  kept, so the next `serve` re-reads the same URL.
- **Deployments keep running.** They are their own systemd units; the daemon
  never stops them on shutdown. Phase 3 owns marking dead ones on restart.
- In-flight builds are left to die with the process; the `.built` marker makes
  a partial build indistinguishable from "never built", so it is rebuilt later
  (docs/07 invariant 4).

### 7. Coexistence

The CLI and the daemon open the same `store` and `ports` from
`Config.StateDir` (the same `openState` paths). All state writes go through
`store.Put`/`Update` and `ports.Block`/`Release`, which already take the
`flock` lockfile across processes. The API writes through `reconcile`; it never
reaches around the store or allocator. Cross-process `up`/`up` racing on one
name is no worse under the API than it was under two CLI processes; the only
new serialization (per-name jobs) is in-process, which is the Phase 2 scope.

## Frozen interfaces

### internal/events

```go
package events

type Transition struct {
    Name   string    `json:"name"`
    State  string    `json:"state"`
    URL    string    `json:"url"`
    Commit string    `json:"commit"`
    At     time.Time `json:"at"`
}

// Type is "transition" or "removed". Exactly one of Transition / RemovedName
// is meaningful per Type.
type Event struct {
    Type        string
    Transition  *Transition
    RemovedName string
}

type Hub struct{ /* unexported */ }

func NewHub() *Hub
func (h *Hub) Subscribe() (<-chan Event, func())
func (h *Hub) Transition(name, state, url, commit string, at time.Time)
func (h *Hub) Removed(name string)
func (h *Hub) Close()
```

- `Subscribe` returns a buffered channel and a cancel func. Publish never
  blocks: a full buffer closes (drops) that subscriber. `Close` closes all
  remaining subscriptions and makes later `Publish` a no-op.
- Wire format (the API serializes): `event: transition\ndata: <Transition
  JSON>\n\n` and `event: removed\ndata: {"name":"..."}\n\n`.

### internal/jobs

```go
package jobs

type Runner struct{ /* unexported */ }

func New() *Runner
// Run serializes fn per name: it waits for any prior Run with the same name
// to return, then runs fn and returns fn's error. No queue is kept beyond the
// in-flight one; a second Run for a busy name waits. fn must observe its own
// cancellation; the runner does not cancel fn.
func (r *Runner) Run(name string, fn func() error) error
```

### internal/units (extensions to `Manager`)

```go
// Restart restarts a running unit (systemctl --user restart). A unit that is
// not loaded is an error.
Restart(ctx context.Context, unit string) error

// Follow streams a unit's journal scoped to its CURRENT invocation. It emits
// up to tail historical lines (newest last) then follows (-f until ctx ends),
// calling sink once per complete line. sink errors stop the stream and are
// returned. Returned via ctx.Err() when cancelled; nil at natural end.
Follow(ctx context.Context, unit string, tail int, sink func(string) error) error
```

Implementation notes: `journalctl --user -u <unit> -o cat
_SYSTEMD_INVOCATION_ID=<id> -n <tail> -f`, read line-by-line with a 1 MiB
scanner buffer. The invocation id is read once up front (`systemctl --user
show <unit> -p InvocationID --value`); empty id → return immediately (the unit
is not running). Factor the argv out as a pure function so a test pins that the
invocation id and `-f` are present. The transient manager's `Restart` is
`systemctl --user restart <unit>`.

### internal/reconcile (extensions)

```go
type Options struct {
    // ... existing fields unchanged ...
    OnTransition func(d store.Deployment) // after each successful state write
}

func (o *Orchestrator) Restart(ctx context.Context, name string) (store.Deployment, error)
func (o *Orchestrator) Redeploy(ctx context.Context, name string) (store.Deployment, error)
func (o *Orchestrator) Delete(ctx context.Context, name string) error
```

- `Up(ctx, repoName, ref, name)` keeps its signature; it becomes
  `up(ctx, repo, ref, name, forceBuild=false)`. `Redeploy` reads the record,
  then calls `up(ctx, rec.Repo, rec.Ref, name, forceBuild=true)`. `forceBuild`
  passes `force` to `build.Run` and forces a rebuild of the current commit.
- Build output is always written to `<BuildsDir>/<repo>/<commit>/build.log`
  (created/truncated on a fresh or forced build; left alone when the `.built`
  marker is reused), passed as `build.Spec.Log`.
- `Restart` requires the record to be `process` and `live`, then
  `units.Restart(appUnit)`. No state change, no event.
- `Delete`: stop the app and node units (best-effort, idempotent),
  `store.Delete(name)`, `ports.Release(name)`, remove
  `<state>/nodes/<name>`, best-effort. It does not remove builds or mirrors.
  The API publishes `removed` after it returns.
- State semantics: with the API writing `building` up front and `reconcile.Up`
  writing `starting` in its step 7 (unchanged order), `building` covers
  resolve+build+node-up and `starting` covers app-start+probe. This is the
  Phase 1 order, not a change to it.

### internal/config (extension)

`Config` gains `HTTPPort int`, parsed from `http_port`. Default: the port part
of `listen` (after `listen`'s own default). A `listen` that does not parse as
`host:port` is a validation error. No other config shape changes.

### internal/api

```go
package api

type Options struct {
    Config    *config.Config
    Store     *store.Store
    Ports     *ports.Allocator
    Orch      *reconcile.Orchestrator // already wired with the seams
    Units     units.Manager           // Journal / Follow for logs
    Hub       *events.Hub
    Jobs      *jobs.Runner
    BuildsDir string                  // defaults to <StateDir>/builds
    Logf      func(format string, a ...any)
    Now       func() time.Time        // defaults to time.Now; tests override
}

type API struct{ /* unexported */ }
func New(o Options) (*API, error)
func (a *API) Handler() http.Handler // Go 1.22 method+path patterns, mounted at /api/
```

`Handler` routes (with `r.PathValue`):

```
GET    /me
GET    /repos
GET    /repos/{repo}/refs
GET    /deployments
POST   /deployments
GET    /deployments/{name}
POST   /deployments/{name}/restart
POST   /deployments/{name}/redeploy
POST   /deployments/{name}/stop
DELETE /deployments/{name}
GET    /deployments/{name}/logs
GET    /events
GET    /health
```

It is mounted in `cmd` as `mux.Handle("/api/", http.StripPrefix("/api",
apiHandler))` with `web.New()` at `/`.

### Wire format

The deployment JSON is `store.Deployment` re-presented so that a zero
`BuiltAt` serializes as `""` (never `"0001-01-01…"`), via a `present(d
store.Deployment)` mapping in the API. Field names are unchanged from
[05-api.md](05-api.md). `GET /api/repos` answers `{"repos":["name",…]}` (an
array of names, symmetric with `{"refs":[…]}`); this shape was not pinned in
05-api.md and is pinned here.

`GET /api/deployments` answers a JSON array (never null). Logs: `follow`
absent/false → `text/plain` tail; `follow=1` → `text/event-stream` framing
each line as `data: <line>\n\n`.

## Error mapping

| Condition | Status | Code |
|---|---|---|
| Malformed JSON, missing `repo` | 400 | `bad_request` |
| Unknown repo, unknown deployment, unknown ref for `repos/{r}/refs` | 404 | `not_found` |
| Name in use; mutating a deployment in a conflicting state (`building`, `stopped` for restart/redeploy) | 409 | `conflict` |
| Unknown branch on create, un-derivable / unsupported kind, bad name | 422 | `invalid` |
| No contiguous port block on create | 503 | `no_ports` |
| Everything else | 500 | `internal` (message must not leak paths or keys) |

Idempotence: `stop` on a stopped deployment is `200`. `restart`/`redeploy` on a
stopped one is `409`. Create requires a non-empty `repo` only; the branch is
optional and defaults to the remote's default branch. No endpoint blocks on
a build.

## Invariants that get a test each

Mutation-check the load-bearing ones: each must fail if the code that enforces
it is removed.

1. **Async create.** `POST` returns `201` with `state:"building"` while the
   build is still in flight (a fake `Orch` whose `Up` blocks on a channel).
2. **Non-blocking publish.** Publishing to a full/dropped subscriber never
   blocks the publisher; a subscriber that stops draining is closed (dropped).
3. **Identity gating.** With `Identity=false`, a request carrying forged
   `Tailscale-User-*` headers yields `authenticated:false` and `login:""` and
   records no caller.
4. **Log path takes no lifecycle lock.** A log request succeeds while the
   store's lockfile is held by another goroutine (the handler never acquires
   it), and `units.Follow`'s argv includes `_SYSTEMD_INVOCATION_ID` (pure argv
   test).
5. **Terminal states stay authoritative through the API.** A `stop` that wins a
   race with an in-flight `redeploy`/`Up` leaves the record `stopped`, never
   `live` (carry-over of the Phase 1 regression, exercised at the API seam).
6. **URL is only ever read.** The API echoes `record.URL` verbatim; there is no
   code that constructs a URL from name/tailnet.
7. **`removed` fires and the record is gone.** After `DELETE`, `store.Get`
   returns not found, the port block is released, and a `removed` event was
   published.

## Testing and tooling

`go build ./...`, `go test ./...`, `go vet ./...` (and `-tags dev`) pass with
no Node. `internal/api` is driven by a fake-backed `reconcile.Orchestrator`
(the same fake `units`/`nodes` seam Phase 1 uses) plus a `git` repo fixture for
refs; it must not need systemd or a tailnet. `internal/events` and
`internal/jobs` are pure and race-clean. No sleeps as synchronisation.

Extend `hack/e2e/run.sh` (or add a sibling) to drive the API end to end:
`serve` (stub `tssp` for offline), `POST /api/deployments`, poll
`GET /api/deployments/{name}` and `GET /api/events` until `live`, fetch the
app on its local port, stream logs for both streams, `stop`, and `DELETE`.
Assert that killing `serve` leaves a deployment's app+node units active.
Offline mode (`TAILDEPLOY_E2E_STUB=1`) must keep working.
