# Config

One TOML file. Defaults at the top level, per-repo overrides, and declared
services. Ad-hoc previews are created through the API using the same repo
definitions.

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

The allowlist the UI offers, and where per-repo build configuration lives.

| Key | Meaning |
|---|---|
| `name` | Short identifier used in the API, the UI, and the derived node name. |
| `url` | Clone URL. Never committed in this repository — see below. |
| `build`, `run` | Optional override tables, same keys as `[defaults.*]`. |
| `env_file` | Optional path to a `0600` file of `KEY=value` lines. Defaults to `<state_dir>/deployments/<name>/env`. |

## `[[service]]`

A declared deployment, created at startup and kept running. A preview is the
same record created through the API instead.

| Key | Meaning |
|---|---|
| `name` | Required. The URL label. Must be unique. |
| `repo` | Required unless `port` is set. |
| `ref` | Branch or tag. Empty means pinned — deploy on demand only. |
| `port` | Required for `external`. The local port to adopt. |
| `build`, `run`, `env_file` | Optional overrides. |

## Kind derivation

In order, first match wins:

1. `run.command` is non-empty → **`process`**
2. `build.output` is non-empty → **`static`**
3. `port` is set → **`external`**
4. otherwise → **invalid**, and startup fails with a message naming the service

Kind is never declared in the config. If a deployment is ambiguous, the config
is wrong, not the derivation.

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

# A static site: defaults produce it, because build.output is set.
[[service]]
name = "docs-preview"
repo = "dashboard"
ref  = "main"

# A long-running service with its own ports.
[[service]]
name = "kv-staging"
repo = "kv-service"
ref  = "main"

# Adopt a port something else already runs on this box.
[[service]]
name = "metrics"
port = 9090
```

## Validation

Startup must fail, with a message naming the offending key, when:

- `state_dir` is missing or not writable
- `auth_key_file` is missing, empty, or not mode `0600`
- `Linger` is not enabled for the current user (see [03-runtime.md](03-runtime.md))
- a `service` has no `name`, or a duplicate `name`
- a `service` matches none of the kind derivation rules
- a `name` does not survive node-name sanitisation to a non-empty label
- a `repo` referenced by a `service` is not defined

Validation errors are fatal and are printed on stderr with a non-zero exit. The
daemon does not half-start.
