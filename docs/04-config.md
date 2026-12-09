# Config

Two files, two owners.

- **`taildeploy.toml`** is host and operator configuration: where state lives,
  what the daemon listens on, how it registers nodes, the host-wide run health
  path, and the fixed port block every deployment reserves. It carries no build
  or run *command*. It is read once at startup.
- **`<state_dir>/projects.json`** is the project list: the names, clone URLs,
  and per-project build and run a create request resolves against. It is
  daemon data, written by `taildeploy project add|ls|rm` and by the daemon's API
  (`POST`/`PUT`/`DELETE /api/projects`) while the daemon runs.

There are no declared deployments in either file. Every deployment is created on
demand through the same request ([05-api.md](05-api.md)); the two files supply
the project allowlist and the host run scalars a request may override.

## `taildeploy.toml`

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
| `port_block` | `16` | Consecutive loopback ports every deployment reserves. |

Parsing is **strict**: an unknown key is a fatal error naming the key, so a
leftover `[[project]]` table (projects live in `projects.json` now) or a removed
`output = ...` fails loudly instead of being silently ignored:

```
parse taildeploy.toml: unknown key(s): project, project.name, project.url
```

### `[defaults.run]`

The host-wide run health path a project inherits. There is deliberately **no host
build or run command**: a script is project-specific, so one host default could
not be right for two projects. `[defaults.build]` and `[defaults.run] command`
are unknown keys and fail startup.

```toml
[defaults.run]
health = ""  # optional HTTP path used for readiness
```

### `port_block`

How many consecutive loopback ports every deployment reserves. The default is
**16**. The block starts at `PORT0`, the port the node fronts, and the rest is
headroom for an application that opens more than one listener.

```toml
port_block = 16
```

A user never states a count: the block is the same for every deployment. When
`port_block` changes, an existing deployment keeps the block it already has —
resizing it could move `PORT0`, which the node is pinned to (see
[02-architecture.md](02-architecture.md)).

A project declares its own build and run in `projects.json`; a create request may
override either. `command` is always an **argv array**, never a shell string. If
a project genuinely needs shell features, use `["/bin/sh", "-c", "..."]`
explicitly and accept that a shell then sits in the process tree.

### `[gc]`

The release garbage collector runs once at startup and then every `interval`. It
deletes a release only when no deployment record and no build in flight refers
to it, so a stopped or failed deployment keeps its release for as long as its
record exists; a record written before `release` existed falls back to its
`commit`. It also removes a leftover build scratch directory (`.tmp`) from a
release that stays, and finishes a delete an earlier crash interrupted.

```toml
[gc]
enabled  = true      # run at startup and on interval
interval = "1h"      # how often to run while serving
min_free = "1GiB"    # a build refuses to start below this much free space
```

`min_free` accepts a bare byte count or a `KiB`/`MiB`/`GiB`/`TiB` suffix
(1024-based), or `KB`/`MB`/`GB`/`TB` (1000-based). A build that finds less than
`min_free` free on the state filesystem fails at once with a clear error rather
than dying inside the compiler with `no space left on device`.

## `<state_dir>/projects.json`

The project list the API and the create form offer, and where per-project
build/run overrides live. One JSON object with a `projects` array:

```json
{
  "projects": [
    {
      "name": "dashboard",
      "url": "git@github.com:example/dashboard.git"
    },
    {
      "name": "kv-service",
      "url": "git@github.com:example/kv-service.git",
      "build": { "command": ["go", "build", "-o", "../kv", "./cmd/kv"] },
      "run": {
        "command": ["${RELEASE}/kv", "--data=${DATA}", "--http=localhost:${PORT0}"],
        "health": "/healthz",
        "env": { "APP_ENV": "staging" }
      }
    }
  ]
}
```

An entry with no `run.command` — one added with `taildeploy project add`, or a
hand-edited file — can be stored but cannot be deployed until a run command is
set.

| Field | Meaning |
|---|---|
| `name` | Short identifier used in the API, the UI, and the derived node name. Unique. |
| `url` | Clone URL. Never committed in this repository — see below. |
| `build`, `run` | The project's build and run. `build` is optional — absent means no build step. `run` must carry a `command` for the project to be deployable; the API refuses a write without one, because there is no host default. `run.env` is a map of non-secret environment (see below). |
| `ephemeral`, `temporary`, `ttl_days` | Optional deployment lifecycle defaults for creates from this project. `ephemeral` omitted means true and `temporary` omitted means false; `ttl_days` omitted means 7 when the effective temporary is true. A create request overrides each. |

Two entries may share one `url`. That is how a monorepo with several deployable
targets — a web app and an API in one repository — is expressed; the CLI adds
them as two projects, and nothing dedupes or coordinates between them.

Writes are atomic (temp file, fsync, rename, fsync the directory) and
serialized by a process mutex plus an advisory lock on `<state_dir>/.lock`, so
the CLI and a running daemon cannot lose an update. There is no database; it is
a JSON file.

State written by a pre-rename version is **refused**, not read: a `repos.json`
left in the state directory makes `projects.Open` fail and name the one fix
delete the state directory and recreate. There is no compatibility read, so a
stale file must not silently present an empty project list over old records.

The `project` command manages it:

```
taildeploy project add <name> <url>   # add an entry (name and url only)
taildeploy project ls                 # NAME<TAB>URL, in file order
taildeploy project rm <name>          # remove an entry
```

`project add` sets only `name` and `url`, so an entry it adds has no run command
and cannot be deployed until one is set — `build`/`run` are written by editing
the file or through the API, not by the CLI. `POST` and `PUT /api/projects`
refuse an entry whose `run.command` is empty; `DELETE /api/projects/{project}`
removes one — see [05-api.md](05-api.md). Both writers go through the same
`internal/projects` store, so they cannot lose each other's update.

## How a create resolves a project

A create request is `{project, branch?, name?, ephemeral?, temporary?, ttl_days?,
build?, run?}` ([05-api.md](05-api.md)). Two chains layer, each layer winning over
the next:

1. **scripts:** the request's `build`/`run` (an omitted field falls through),
   then the project's `build`/`run` from `projects.json`. The host supplies only
   the run health path — `[defaults.run] health` — never a command.
2. **lifecycle:** the request, then the project, then the constants — ephemeral
   true, temporary false, and seven days when temporary. The request's zero
   values mean "not set", so a project declares a temporary-preview or a
   persistent default once and every create inherits it; a request can still
   send `temporary: false` to override a project that defaults to temporary.

The resolved values — and the project's clone URL — are then **persisted in the
deployment record**. A redeploy, a poll converge, and crash recovery read the
record, not `projects.json` and not the config, so a deployment keeps working even
after its project is removed from `projects.json`.

The record is the source of truth for what runs. Once created, the effective
build, run, and lifecycle are written into it, together with the absolute
expiry. There is no host-level lifecycle default: the constants are the bottom
layer, a project is the only file that can declare one, and a temporary
deployment's deadline lives on its record, computed once at creation.

## The run command

A deployment is a process on an allocated local port, so it must have a
`run.command`. The release is the kept checkout, and `WorkingDirectory=` points
at it. A create request whose effective `run.command` — its own or the project's
from `projects.json`; there is no host default — is empty is rejected with a
`422`. The API also refuses to *write* a project whose `run.command` is empty, so
an unrunnable project is caught when it is saved rather than at every create.

### Placeholders

`run.command` is an argv array, and an argument may carry placeholders that the
reconciler substitutes before the unit is started:

| Placeholder | Value |
|---|---|
| `${PORT0}` … `${PORTn-1}`, `${PORT}` | The deployment's stable port block; `${PORT}` is an alias for `${PORT0}`. |
| `${DATA}` | The deployment's data directory, `<state_dir>/deployments/<name>/data`. |
| `${PUBLIC_URL}` | The node's URL, read from the node. Empty until the node reports it. |
| `${RELEASE}` | The release root, `<state_dir>/builds/<project>/<commit>`: the parent of the checkout, where a build's `-o ../x` output lands. |
| `${SRC}` | The checkout itself, `<state_dir>/builds/<project>/<commit>/src`, which is `WorkingDirectory=`. |

An unknown placeholder is left untouched, so a literal `${FOO}` the application
understands survives.

### The first argument must not be a relative path

systemd resolves `ExecStart`'s first token as an **absolute path** or as a
**bare name** looked up on `PATH`. It is never resolved against
`WorkingDirectory`. The obvious way to run the binary a build just produced —
`"../kv"`, because the build ran with the checkout as its working directory —
therefore fails at start:

```
Failed to find executable ../kv: No such file or directory
```

even though the build succeeded and wrote the file. Creation refuses such a
command with a `422` naming the fix. Exactly three shapes are accepted as the
first argument:

- a bare name resolved on `PATH` (`go`, `node`);
- an absolute path (`/usr/bin/env`);
- a placeholder-led path that expands to one (`${RELEASE}/kv`, `${SRC}/run.sh`).

Anything else containing a `/` — `./x`, `../x`, `sub/x` — is refused. The rule
is applied when a deployment is created, never when a record is read, so an
existing deployment keeps working untouched.

## Ports

Every deployment gets a block of `port_block` consecutive free ports (16 by
default), allocated once and reused by every release. The count is host-wide, not
a project or request field — see `port_block` above.

- Exported as `PORT0` … `PORTn-1`, plus `PORT` as an alias for `PORT0`.
- Reserved in `<state_dir>/ports.json` so a restart reuses the same block.
- **The block must not move between releases.** If it did, the node would have
  to be re-pointed, which means restarting it, which breaks the stable-URL
  property. See [02-architecture.md](02-architecture.md).

Some applications bind internal listeners to the wildcard address rather than
loopback. That puts those ports on the host's network. Nothing in v1 prevents
it; the mitigations are firewalling or, later, a container tier.

## Declared `env` (non-secret configuration)

`run.env` is a map of `NAME: value`, declared per project in `projects.json` or in a
create request that carries `run`. It is for configuration, not secrets: the
values are passed to the unit as `systemd-run --setenv=NAME=value`, are visible
to `systemctl show`, and are echoed back in the deployment record. Secrets stay
in the file below.

```json
"run": {
  "command": ["${RELEASE}/kv", "--addr=localhost:${PORT0}", "--env=${APP_ENV}"],
  "env": { "APP_ENV": "staging", "LOG_LEVEL": "debug" }
}
```

- Every declared value is also a `${NAME}` placeholder inside `run.command`.
- **Precedence, lowest to highest.** The process-derived environment (`PORT0`…
  `PORTn-1`, `PORT`, `DATA`, `PUBLIC_URL`, `RELEASE`, `SRC`, `PATH`) is laid down
  first; a declared `env` entry with the same name wins over it. A deployment's
  `EnvironmentFile` is applied after both, so the per-deployment env file still
  wins at runtime — which is the intent for secrets.
- **Names** must match `[A-Za-z_][A-Za-z0-9_]*`. Anything else is a `422` at
  creation.
- **Values** are passed to the unit literally, as one
  `systemd-run --setenv=NAME=value` argument: systemd-run performs no specifier
  expansion and needs no quoting, so a value containing `"`, `\`, or `%`
  reaches the process unchanged. A value containing a control character — a
  newline in particular — is refused at creation, because systemd rejects
  non-printable environment values.
- Declared `env` is merged key by key across the layers, like every other field:
  the request wins over `projects.json`. There is no host-level `env` default:
  `[defaults.run] env` is an unknown key and is rejected at load.

## Secrets

Secrets never appear in config, never appear in `ExecStart`, and never appear in
a unit file. (Declared `env` above is the opposite case by design: it is
configuration, and it is passed to the unit as a plain `--setenv` value.)

- A deployment's env file is `<state_dir>/deployments/<name>/env`: a `0600` file
  of `KEY=value` lines, passed to the unit with `EnvironmentFile=-<path>`. There
  is no per-project `env_file` in `projects.json`.
- The leading `-` means a missing file is not fatal, so a deployment with no
  secrets works without one.
- Values in that file are read by the application from its environment. They are
  **not** available for substitution into `run.command` — by design, because
  anything substituted into `ExecStart` is visible to `systemctl show` and to
  every user on the box. Declared `env` is, and that is exactly why it is for
  non-secrets.

`taildeploy` never writes secret values. It references files the operator
creates.

## Example

`taildeploy.toml`:

```toml
state_dir     = "/var/lib/taildeploy"
listen        = "127.0.0.1:8080"
ui_name       = "taildeploy"
auth_key_file = "/etc/taildeploy/authkey"
tag           = "tag:preview"
poll_interval = "30s"

port_block = 16

[defaults.run]
health = "/healthz"
```

`/var/lib/taildeploy/projects.json` (or via the CLI):

```json
{
  "projects": [
    {
      "name": "dashboard",
      "url": "git@github.com:example/dashboard.git",
      "run": { "command": ["npm", "start"] }
    },
    {
      "name": "kv-service",
      "url": "git@github.com:example/kv-service.git",
      "build": { "command": ["go", "build", "-o", "../kv", "./cmd/kv"] },
      "run": {
        "command": ["${RELEASE}/kv", "--http=localhost:${PORT0}", "--url=${PUBLIC_URL}"],
        "health": "/healthz",
        "env": { "APP_ENV": "staging" }
      }
    }
  ]
}
```

Deployments are created on demand, e.g.

```
POST /api/deployments {"project":"dashboard"}                      # default branch -> "dashboard"
POST /api/deployments {"project":"dashboard","branch":"feature/x"} # -> "dashboard-feature-x"
POST /api/deployments {"project":"dashboard","run":{"command":["npm","start"]}}
```

## Validation

Startup must fail, with a message naming the offending key, when:

- the config contains an unknown key (`project`, `output`, …)
- `state_dir` is missing or not writable
- `auth_key_file` is missing, empty, or not mode `0600`
- `listen` does not parse as `host:port`
- `gc.interval` is not a positive duration
- `gc.min_free` is unparseable or negative

The `Linger=yes` requirement is checked at startup by `cmd/taildeploy`'s
preflight, not by config parsing (see [03-runtime.md](03-runtime.md)). A project
whose effective `run.command` is empty is not a startup error: a create request
can supply one.

Validation errors are fatal and are printed on stderr with a non-zero exit. The
daemon does not half-start.
