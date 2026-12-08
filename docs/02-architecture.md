# Architecture

## The one rule

**A deployment's only job is to be a local port. The node is always the same.**

Everything that can be published on a tailnet — a preview, an internal service,
a database, something already running — reduces to *something listening on a
stable loopback port, fronted by a `tssp` node*. Everything below the port may
differ; nothing above it does.

If you find yourself special-casing a deployment kind anywhere above the port,
the abstractions are wrong.

## Three kinds, derived not declared

| Kind | Build | Run | The node fronts |
|---|---|---|---|
| `process` | optional | a command on an allocated port block | port 0 of that block |
| `static` | optional | nothing — the daemon serves the release directory | the deployment's port |
| `external` | none | nothing — adopt a port something else owns | that port |

Derivation, in order: `run.command` set → `process`; else `build.output` set →
`static`; else `port` set → `external`. If none match, the config is invalid.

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
internal/config/      TOML, defaults, per-repo overrides, kind derivation
internal/naming/      repo + ref -> node name                          [done]
internal/git/         bare mirror, ref resolution, checkout at commit
internal/build/       build command -> release, atomic marker
internal/ports/       a stable contiguous block per deployment
internal/units/       systemd unit generation and control; injectable
internal/nodes/       node lifecycle and journal reading
internal/static/      per-deployment file server and symlink activation
internal/spec/        the shared Build/Run value types (leaf, no deps)
internal/store/       deployment records
internal/deploy/      the one creation receiver: request -> building record
internal/reconcile/   desired commit vs live, on a poll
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
| `name` | The URL label. Unique. Derived from the repo and branch, or given. |
| `repo`, `ref` | Source. `ref` is the resolved branch; a created deployment always tracks one. |
| `commit` | The commit currently built or building. |
| `kind` | Derived from the effective build/run at creation. |
| `build`, `run` | The effective scripts, from the create request or the repo's fallback. The record, not the config, is what a redeploy runs. |
| `ephemeral` | Whether the node is registered as ephemeral. True by default. |
| `ports` | The allocated block, persisted. |
| `url` | Learned once from the node, then never recomputed. |
| `state` | See below. |
| `env_file` | Path to a `0600` file of `KEY=value` lines. |
| `tag`, `identity` | Node configuration. |

## States

```
building -> starting -> live
                    -> failed
        any --------> stopped
```

`failed` and `stopped` are terminal and authoritative. A later transition must
not overwrite them, so a concurrent stop cannot be reversed.

## State on disk

```
<state_dir>/mirrors/<repo>.git
<state_dir>/builds/<repo>/<sha>/{src,meta.json,.built}
<state_dir>/deployments/<name>/{deployment.json,env,data/,releases/<sha>/,current}
<state_dir>/nodes/<hostname>/tailscaled.state
<state_dir>/ports.json
```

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
