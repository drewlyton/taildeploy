# Config

One TOML file. Defaults at the top level, per-repo overrides, and a repo
allowlist. Every deployment is created on demand through the same request
([05-api.md](05-api.md)) — the config supplies the allowlist and the fallback
build/run that a request may override. There are no declared deployments.

## Top level

| Key | Default | Meaning |
|---|---|---|
| `state_dir` | required | Everything below lives here. Must be writable. |
| `listen` | `127.0.0.1:8080` | Where the daemon serves the API and UI. Loopback only; the node fronts it. |
| `ui_name` | `taildeploy` | The daemon's own node name, so the UI is at `https://<ui_name>.<tailnet>.ts.net`. |
| `auth_key_file` | required | Path to a reusable auth key that may register nodes. Mode `0600`. |
| `tag` | none | ACL tag applied to every deployment node. |
| `identity` | `false` | Inject the caller's tailnet identity as headers. |
| `poll_interval` | `30s` | How often tracked refs are checked. |
| `memory_max` | `2G` | Default `MemoryMax` for application units. |
| `cpu_quota` | `100%` | Default `CPUQuota`. |
| `tasks_max` | `256` | Default `TasksMax`. |
| `http_port` | none | API port. Defaults to the port in `listen`. |

## `[defaults.build]` and `[defaults.run]`

Applied to every repo unless overridden.

```toml
[defaults.build]
command = ["npm", "ci"]
before  = ["npm", "ci"]      # optional; runs before command in the same checkout
output  = "dist"             # presence of this makes a deployment `static` by default

[defaults.run]
command = []                 # argv. Presence of this makes a deployment `process`.
ports   = 1                  # how many consecutive ports to allocate
health  = ""                 # optional HTTP path used for readiness
```

`command` is always an **argv array**, never a shell string. If a repo genuinely
needs shell features, use `["/bin/sh", "-c", "..."]` explicitly and accept that
a shell then sits in the process tree.

## `[[repo]]`

The allowlist the UI offers, and where per-repo build/run fallbacks live.

| Key | Meaning |
|---|---|
| `name` | Short identifier used in the API, the UI, and the derived node name. |
| `url` | Clone URL. Never committed in this repository — see below. |
| `build`, `run` | Optional override tables, same keys as `[defaults.*]`. These are the fallback a create request overrides. |
| `env_file` | Optional path to a `0600` file of `KEY=value` lines. Defaults to `<state_dir>/deployments/<name>/env`. |

## Kind derivation

A deployment's kind is derived at create time from the effective `build`, `run`,
and `port` — the request's values over the repo's fallback. In order, first
match wins:

1. `run.command` is non-empty → **`process`**
2. `build.output` is non-empty → **`static`**
3. `port` is set → **`external`**
4. otherwise → **invalid**, and the create request is rejected with a `422`

Kind is never declared. If a deployment is ambiguous, the request (or the
fallback it lands on) is wrong, not the derivation. The reconciler supports
`process` today; a request that derives `static` or `external` is rejected until
Phase 5.

Once created, the effective `build`, `run`, and `ephemeral` are written into
the deployment record, and a redeploy reads them back — not the config. The
record is the source of truth for what runs.

## Ports

A `process` deployment with `run.ports = n` gets a block of `n` consecutive free
ports, allocated once and reused by every release.

- Exported as `PORT0` … `PORTn-1`, plus `PORT` as an alias for `PORT0`.
- Reserved in `<state_dir>/ports.json` so a restart reuses the same block.
- **The block must not move between releases.** If it did, the node would have
  to be re-pointed, which means restarting it, which breaks the stable-URL
  property. See [02-architecture.md](02-architecture.md).

Some applications bind internal listeners to the wildcard address rather than
loopback. That puts those ports on the host's network. Nothing in v1 prevents it;
the mitigations are firewalling or, later, a container tier. Be aware of it when
choosing a block.

## Secrets

Secrets never appear in config, never appear in `ExecStart`, and never appear in
a unit file.

- `env_file` names a `0600` file of `KEY=value` lines. It is passed to the unit
  with `EnvironmentFile=-<path>`.
- The leading `-` means a missing file is not fatal, so a deployment with no
  secrets works without one.
- Values in that file are read by the application from its environment. They are
  **not** available for substitution into `run.command` — by design, because
  anything substituted into `ExecStart` is visible to `systemctl show` and to
  every user on the box.

`taildeploy` never writes secret values. It references files the operator
creates.

## Example

```toml
state_dir     = "/var/lib/taildeploy"
listen        = "127.0.0.1:8080"
ui_name       = "taildeploy"
auth_key_file = "/etc/taildeploy/authkey"
tag           = "tag:preview"
poll_interval = "30s"

[defaults.build]
command = ["npm", "ci"]
output  = "dist"

[defaults.run]
ports = 1

[[repo]]
name = "dashboard"
url  = "git@github.com:example/dashboard.git"

[[repo]]
name = "kv-service"
url  = "git@github.com:example/kv-service.git"

  [repo.build]
  command = ["go", "build", "-o", "../kv", "./cmd/kv"]
  output  = ""

  [repo.run]
  ports   = 3
  command = ["../kv", "--data=${DATA}", "--http=localhost:${PORT0}",
             "--metrics=localhost:${PORT1}", "--grpc=localhost:${PORT2}",
             "--url=${PUBLIC_URL}"]
  health  = "/healthz"

# The repos above are the allowlist; deployments are created on demand, e.g.
#   POST /api/deployments {"repo":"dashboard"}                      # default branch -> "dashboard"
#   POST /api/deployments {"repo":"dashboard","branch":"feature/x"} # -> "dashboard-feature-x"
# A request may also carry its own "build"/"run" to override the fallback here.
```

## Validation

Startup must fail, with a message naming the offending key, when:

- `state_dir` is missing or not writable
- `auth_key_file` is missing, empty, or not mode `0600`
- `listen` does not parse as `host:port`

The `Linger=yes` requirement is checked at startup by `cmd/taildeploy`'s
preflight, not by config parsing (see [03-runtime.md](03-runtime.md)). A repo
whose fallback cannot derive a kind is not a startup error: a create request can
supply its own `run.command`.

Validation errors are fatal and are printed on stderr with a non-zero exit. The
daemon does not half-start.
