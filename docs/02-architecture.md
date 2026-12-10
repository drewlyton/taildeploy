# Architecture

## The one rule

**A deployment's only job is to be a local port. The node is always the same.**

Everything that can be published on a tailnet — a preview, an internal service,
a database, something already running — reduces to *something listening on a
stable loopback port, fronted by a `tssp` node*. Everything below the port may
differ; nothing above it does.

If you find yourself special-casing how a deployment is served anywhere above
the port, the abstractions are wrong.

## One kind: a process on an allocated port

A deployment is an optional build, a run command on an allocated port block,
and a node fronting port 0 of that block. There is no kind field and nothing is
derived: a create request must name a `run.command`, or it is rejected. `static`
and `external` were speculative surface, not a storage model for a real need,
and are not in v1; see [09-decisions.md](09-decisions.md).

## Projects

A deployment is created from a **project**: a name, a clone URL (its source),
and the build/run and lifecycle defaults that make that source deployable. The
project is the top-level, operator-managed primitive — `projects.json`, the API,
and the UI manage it — and it is deliberately flat: one project is one deployable
target, so a monorepo is several projects sharing one source. The source is an
attribute, not an identity; the clone URL is not unique. A deployment's record
captures the effective scripts and lifecycle, so the project is needed only at
creation. See [11-projects.md](11-projects.md) and [09-decisions.md](09-decisions.md)
("A project, not a repo, is the primitive").

## Why this shape

A deployment platform is mostly ingress: DNS records, certificates, a reverse
proxy, an auth layer, public exposure. On a tailnet all five already exist. The
node *is* the address; the certificate comes from the network; one node per app
means no virtual-host routing; the ACL is the auth layer; and nothing is
publicly reachable by construction.

What is left is a build, a process, and a node. That is why this is one binary
and a config file.

## Components

```
cmd/taildeploy/       CLI and daemon entry point
internal/config/      TOML host settings, and the build/run defaults
internal/projects/       the project list (projects.json): add, get, list, remove
internal/naming/      project + branch -> node name                      [done]
internal/git/         remote ref resolution; shallow fetch of one ref
internal/build/       build command -> release, atomic marker
internal/ports/       a stable contiguous block per deployment
internal/fsutil/      the one atomic file write and writable-dir check
internal/units/       transient systemd unit control, readiness probe, listener discovery; injectable
internal/nodes/       node lifecycle and journal reading
internal/spec/        the shared Build/Run value types and their merge (leaf, no deps)
internal/store/       deployment records
internal/lockfile/    the advisory file lock the state stores share
internal/deploy/      the one creation receiver: request -> building record
internal/reconcile/   desired commit vs live, on a poll
internal/events/      the best-effort SSE fan-out hub
internal/jobs/        the per-name serialized job runner
internal/api/         HTTP JSON + SSE
internal/web/         embedded SPA, plus the dev proxy
web/                  the React application
hack/spike/           the prototype harness, generalised
```

## Two stable layers

**The node is stable.** It is created once per deployment and outlives every
release. It points at a fixed `127.0.0.1:<port0>` for its whole life. A rebuild
restarts the *application* on those same ports and never touches the node.

This is the single most important consequence of the one rule. It is what keeps
URLs stable, it is why the node layer needs no rebuild-awareness, and it is why
the port block must be allocated once and reused rather than per release.

**The port block is stable.** Allocated once per deployment, persisted, reused
by every release. This is a requirement, not an optimisation: if the port moved
between releases, the node would have to be re-pointed, and re-pointing means
restarting it.

## Data flow

```
                 poll every N seconds
config.toml ──► reconciler ──► git ls-remote ──► compare to stored commit
                     │
                     │ changed
                     ▼
                  build ──► release on disk ──► atomic .built marker
                     │
                     │ built
                     ▼
              stop old app unit ──► start new app unit on the SAME ports
                     │                       (node untouched)
                     ▼
              probe readiness ──► live
```

A failed build never stops the running release. It marks the deployment failed
and leaves the working one alone.

## The deployment record

| Field | Meaning |
|---|---|
| `name` | The URL label. Unique. Derived from the project and branch, or given. |
| `project`, `repo_url` | Source. `project` names the project in projects.json; `repo_url` is the clone URL captured at creation, so a redeploy survives the project being removed from projects.json. |
| `ref` | The resolved branch; a created deployment always tracks one. |
| `commit` | The commit currently built or building. |
| `build`, `run` | The effective scripts, from the create request or the project's fallback. The record, not the config, is what a redeploy runs. |
| `ephemeral` | Whether the node is registered as ephemeral. The project's default, else true. |
| `temporary`, `ttl_days`, `expires_at` | A temporary deployment's lifetime in days and the absolute deadline it was created with. Empty/false for a persistent one. When `expires_at` passes the deployment is stopped (never deleted) and can be resumed. A record written before these fields exist is persistent. |
| `ports` | The allocated block, persisted. |
| `url` | Learned once from the node, then never recomputed. |
| `state` | See below. |
| `tag` | The ACL tag applied to the node: the configured `tag` when one is set, otherwise the tags the node reported. `CheckTag` fails the deployment when a configured tag is missing from the applied set. |
| `created_at`, `updated_at`, `built_at` | Timestamps. `built_at` is the release's build time, read from its `meta.json`, so a reused release keeps the time it was actually built. |

## States

```
building -> starting -> live
                    -> failed
        any --------> stopped
```

`failed` and `stopped` are terminal and authoritative. A later transition must
not overwrite them, so a concurrent stop cannot be reversed. The only way out of
`stopped` is an explicit resume, which claims the record before any build runs
(see [09-decisions.md](09-decisions.md)).

A temporary deployment that reaches its `expires_at` is written `stopped` by
the reconciler — the same terminal state an explicit stop produces — so its
record, URL, and port block survive and `Resume` can bring it back. A temporary
deployment is never brought up after a reboot; a non-temporary one is recovered
on `serve` start (docs/03, docs/09).

## State on disk

```
<state_dir>/projects.json
<state_dir>/builds/<project>/<sha>/{src,.tmp,build.log,meta.json,.built}
<state_dir>/deployments/<name>/{deployment.json,env,data/}
<state_dir>/nodes/<hostname>/tailscaled.state
<state_dir>/ports.json
<state_dir>/trash/<project>/<sha>/      # a release mid-delete
```

There is no per-repository state. A build materializes its commit into
`builds/<project>/<sha>/src` by fetching that one ref at depth 1; nothing about a
repository is cached under the state directory between builds.

`.tmp` is the build's own scratch dir: the build command runs with `TMPDIR` and
`GOTMPDIR` pointing at it, so a build killed by a restart leaves its leftovers
inside the release it was writing rather than in the system temp dir. The build
steps also run with `GOFLAGS` carrying `-trimpath`: every commit is built at its
own path, and without that a toolchain's shared cache can never be reused across
commits. See [09-decisions.md](09-decisions.md) ("A build runs with -trimpath").
A release is reclaimed by the garbage collector (internal/gc) when no deployment
record and no build in flight refers to it; a release being deleted is renamed
under `trash/` first, so an interrupted delete is finished on the next sweep.
`data/` is never collected.

`<state_dir>/nodes/` must persist. Losing it costs a new node, a new URL, and a
new certificate. The daemon must fail loudly if it is not writable.

`data/` is the application's `$DATA`: it survives every release.

## The scale limit

Each deployment is a node, so each is a peer in every device's netmap and each
counts against the node limit. This is inherent to the model and not a defect.
Tens of deployments is fine. Hundreds needs path routing behind a shared node,
which requires applications that tolerate a path prefix — and the shared node
loses per-app access control, because one ACL grant then covers everything
behind it.
