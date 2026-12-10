# API

JSON over HTTP on the daemon's own node. The tailnet ACL is the authentication
and authorization layer — there are no tokens, sessions, or users in this
service.

Base path `/api`. All responses are `application/json` unless noted.

## Endpoints

| Method | Path | Purpose |
|---|---|---|
| `GET` | `/api/me` | Who the caller is, if identity injection is on |
| `GET` | `/api/projects` | The project names in `projects.json` |
| `POST` | `/api/projects` | Add a project to `projects.json` |
| `GET` | `/api/projects/{project}` | One project entry, with its build/run overrides |
| `PUT` | `/api/projects/{project}` | Replace a project entry |
| `DELETE` | `/api/projects/{project}` | Remove a project entry |
| `GET` | `/api/projects/{project}/refs` | Remote head names and the default branch for a project |
| `GET` | `/api/deployments` | List every deployment |
| `POST` | `/api/deployments` | Create one. **Returns immediately.** |
| `GET` | `/api/deployments/{name}` | One deployment |
| `POST` | `/api/deployments/{name}/restart` | Restart the application unit, or start it from the record when systemd no longer has it |
| `POST` | `/api/deployments/{name}/redeploy` | Rebuild the current ref and swap |
| `POST` | `/api/deployments/{name}/resume` | Revive a stopped deployment at its stored URL |
| `POST` | `/api/deployments/{name}/stop` | Stop the application and the node |
| `DELETE` | `/api/deployments/{name}` | Stop and remove, including state |
| `GET` | `/api/deployments/{name}/logs` | Log lines, optionally streaming |
| `GET` | `/api/events` | Server-sent events for state changes |
| `GET` | `/api/health` | Liveness, for the daemon itself, plus `disk_free_bytes` on the state filesystem |

## The deployment object

```json
{
  "name": "dashboard-staging",
  "project": "dashboard",
  "ref": "main",
  "commit": "a1b2c3d4e5f6a7b8c9d0e1f2a3b4c5d6e7f8a9b0",
  "build": {"command": ["npm", "ci"]},
  "run": {"command": ["npm", "start"], "health": "/", "env": {"APP_ENV": "staging"}},
  "ephemeral": true,
  "temporary": false,
  "ttl_days": 0,
  "expires_at": "",
  "state": "live",
  "url": "https://dashboard-staging.example.ts.net",
  "ports": [32100],
  "tag": "tag:preview",
  "tracked": true,
  "error": "",
  "created_at": "2026-01-01T00:00:00Z",
  "updated_at": "2026-01-01T00:05:00Z",
  "built_at": "2026-01-01T00:04:30Z"
}
```

- `build` and `run` are the effective scripts for this deployment: the create
  request's, falling back to the project's in `projects.json`. There is no host
  command default — `[defaults.run]` supplies only the health path. They are
  persisted in the record, and a redeploy reads them
  back — the record, not the config, is what runs. Both commands are argv
  arrays, never shell strings. The release is the kept checkout; there is no
  separate artifact path, but `run.command` may name the release root with
  `${RELEASE}` and the checkout with `${SRC}` — see
  [04-config.md](04-config.md) for the full placeholder list. `run.env` is
  non-secret configuration declared per project (or per request); its values are
  passed to the unit as `systemd-run --setenv=NAME=value` and are visible in
  this record, so secrets belong in the deployment's env file, never here.
  Precedence is documented in [04-config.md](04-config.md).
- `ephemeral` is whether the node is registered as ephemeral (control reaps it
  when it goes offline). It defaults to the project's `ephemeral`, or to `true`
  when the project declares none, and is a node property only.
- `temporary`, `ttl_days`, and `expires_at` describe a TTL. `temporary` defaults
  to the project's `temporary`, or to `false`; when it is true the deployment is
  stopped automatically when `expires_at` (RFC 3339 UTC) passes — never deleted.
  `ttl_days` is the lifetime it was created with, and `expires_at` is the
  deadline. All three are empty/false on a persistent deployment, and a
  deployment created before the fields existed is persistent. A temporary
  deployment is a different thing from an ephemeral node: the node's `ephemeral`
  flag reaps the node when it goes offline, while `temporary` bounds the
  deployment's whole lifetime.
- `state` is `building`, `starting`, `live`, `failed`, or `stopped`.
- `url` is empty until the node has reported it, and empty forever if the node
  never came up. It is **read from the node, never computed.** See
  [03-runtime.md](03-runtime.md).
- `error` carries the failure reason when `state` is `failed`, and is empty
  otherwise.
- `tracked` is true when `ref` is set, meaning the reconciler watches it. A
  deployment created through the API always has a branch and is therefore
  tracked.

## Creating a deployment

```
POST /api/deployments
{
  "project": "dashboard",
  "branch": "feature/foo",
  "name": "optional-override",
  "ephemeral": true,
  "temporary": true,
  "ttl_days": 7,
  "build": {"command": ["npm", "ci"]},
  "run":   {"command": ["npm", "start"], "health": "/", "env": {"APP_ENV": "staging"}}
}
```

`project` is the only required field.

- `branch` is a branch or tag. Omitted, the remote's **default branch** is used,
  resolved with `git ls-remote --symref <url> HEAD`. The resolved branch is
  stored in `ref`.
- `name` overrides the derived name. Omitted, it is derived deterministically:
  the project slug alone on the default branch (`dashboard`), `<project>-<branch>`
  otherwise (`dashboard-feature-foo`). The name is the URL label, so it must be
  a clean DNS label, and `ui` is reserved for the daemon's own node.
- `ephemeral` defaults to the project's `ephemeral`, or to `true` when the
  project declares none.
- `temporary` defaults to the project's `temporary`, or to `false`; a request
  may send `false` to override a project that defaults to temporary. When the
  effective value is true, `ttl_days` is the lifetime in days, defaulting to the
  project's `ttl_days` and then to `7` when neither is set; a negative value is a
  `422`. `expires_at` is computed by the server and returned. `ttl_days` is
  ignored when `temporary` is false.
- `build` and `run` override the project's in `projects.json`; an omitted field
  falls back. There is no host command default. `run.env` is merged key by key.
  The effective `run.command` must be non-empty — a
  deployment is a process on a local port — or the request is a `422`. A
  non-empty command whose first argument is a relative path (a `/` that is not
  absolute: `..`, `x/y`) is also a `422`: systemd resolves the first token as an
  absolute path or a bare name on `PATH`, never against the working directory.
  Use `${RELEASE}/<binary>` or `${SRC}/<script>` (see
  [04-config.md](04-config.md)). A `run.env` name that is not
  `[A-Za-z_][A-Za-z0-9_]*`, or a value with a control character, is a `422` too.
  The UI sends `run.env` for its environment editor, and omits the key entirely
  when every row is empty so the project's declared env still applies.

Responds `201` with the deployment in state `building`, **before the build
starts.** A build takes minutes and this is triggered by a button; blocking on
it is the wrong shape. Progress arrives over `/api/events`.

Every creation path — the API and `taildeploy up` — goes through the same
receiver (`internal/deploy`), so the persisted record always carries what was
asked for.

## Resuming a stopped deployment

```
POST /api/deployments/{name}/resume
```

Stopping is a deliberate, terminal state, so only an explicit resume brings a
stopped deployment back: the poll loop and recovery never do (see
[07-reconciler.md](07-reconciler.md)). Resume reuses the deployment's stored
node, port block, and URL, so **the URL does not change**, and it re-registers
the node from the same state directory rather than creating a new one.

It answers `200` with the deployment in state `building` **before the build
starts** — the same asynchronous shape as `redeploy` — and the ref is
re-resolved, so a branch that moved while the deployment was stopped is rebuilt
on the way back; a release already built for the resolved commit is reused. A
`resume` on any state but `stopped` is a `409`, so a live or in-flight
deployment is never silently restarted. An unknown name is `404`.

## Restarting a deployment

`POST /api/deployments/{name}/restart` restarts the application unit of a `live`
deployment and touches nothing else: the release, node, port block, and URL are
untouched, no record is written, and no event is emitted. A name in any other
state is a `409`.

The application units are transient and created with `--collect`, so systemd
*removes* one whose application has exited rather than leaving it inactive: after
a crash there is no unit to restart, and `systemctl restart` answers "Unit ...
not found". That is the case a restart is usually asked for, so a restart that
fails does not surface as an error: the deployment is started from its record
instead, exactly as startup recovery starts a `live` record with no active unit.
That path *does* write the record (`starting`, then `live` again) and re-resolves
the ref, so a deployment whose branch moved while its application was down comes
back at the new commit, which is what the next poll would have done anyway. See
[07-reconciler.md](07-reconciler.md) and [09-decisions.md](09-decisions.md) ("A
restart with no unit starts from the record").

## Listing projects

`GET /api/projects` returns `{"projects": [...]}`: the names in
`<state_dir>/projects.json`, in file order. That file is daemon data, not the TOML
config. It is managed with `taildeploy project add|ls|rm` and with the write
endpoints below. See [04-config.md](04-config.md).

The list is names only: the create form's picker needs nothing else, and
keeping it that way leaves that contract unchanged. A management screen reads
one entry with `GET /api/projects/{project}`.

## Listing refs

```json
{"refs": ["main", "release/1.2", "feature/foo"], "default": "main"}
```

`refs` is populated with `git ls-remote --heads`. Real repositories have
thousands of heads, so the UI must filter client-side or ask for a prefix — an
unpaginated list is a requirement, not an oversight, because the picker needs
full-text search across all of them. It returns an empty array, never `null`.

`default` is the remote's default branch, without the `refs/heads/` prefix, read
with `git ls-remote --symref <url> HEAD` — the same read the creation path uses
to resolve an omitted `branch`. It is `""` when the remote has no HEAD branch,
such as an empty repository; an empty repository is a valid answer, not an
error. A UI presenting the default as the effective choice must use this field
rather than guessing `main` or `master`, because the two always agree by
construction.

An unknown project is `404`. A remote read (ls-remote) or HEAD read failure is `500`; the message is
the fixed `internal error` and never names a URL or a path.

## Managing projects

The project list is daemon data, not the TOML config: `<state_dir>/projects.json`
holds the allowlist a create resolves against plus the per-project build/run
overrides. It is written by the CLI (`taildeploy project add|ls|rm`) and by the
endpoints below, which are the surface a UI manages it with. Every write is
atomic and takes the same advisory lock the CLI takes, so a running daemon and a
`project` command cannot lose an update, and the next create sees a new entry
without a restart.

The entry shape on the wire:

```json
{
  "name": "dashboard",
  "url": "git@github.com:example/dashboard.git",
  "build": {"command": ["npm", "ci"]},
  "run": {"command": ["npm", "start"], "health": "/", "env": {"APP_ENV": "staging"}}
}
```

`build` and `run` are omitted when the project declares none, so a client can
tell "not set" from "set to an empty value". There is no host command default:
`run` must carry a `command` to be deployable, and an absent `build` means no
build step. `ephemeral`, `temporary`, and `ttl_days` are the deployment
lifecycle defaults a create from this project inherits; each is omitted when
undeclared, so "inherit the constant" stays distinct from an explicit `false`,
and a create request overrides any of them. The lifecycle resolution is in
[04-config.md](04-config.md).

### `POST /api/projects`

Add one entry. `name` and `url` are required; `build` is optional and `run` must
carry a `command`. Answers `201` with the entry.

- A duplicate `name` is a `409`.
- A missing or unusable `name`, a missing `url`, a negative `ttl_days`, a `run`
  with no `command`, or a `run` systemd could not carry — a relative first
  argument, an illegal `run.env` key or value — is a `422`. These are the create
  path's rules applied
  at write time, so a project that could never produce a runnable deployment is
  refused here rather than failing every create for it.
- The URL is **not fetched**. A write does not depend on the remote being
  reachable; an unreachable remote fails later, at refs or create.

### `GET /api/projects/{project}`

One entry, including its overrides. An unknown name is `404`. `GET /api/projects`
stays a list of names; a management screen reads the entries it displays with
this endpoint.

### `PUT /api/projects/{project}`

Replace the entry, preserving its position in the list. It is a whole-entry
write: an omitted `build`, `ephemeral`, `temporary`, or `ttl_days` clears that
field, so the object a client read back with `GET` round-trips. `run` is
required and must carry a `command`, so it always travels. A `name` in the body
must be absent or equal to the path — an edit cannot rename — and is a `422`
otherwise. An unknown name is a `404`, a missing `url` or `run.command` is a
`422`. Answers `200` with the entry.

### `DELETE /api/projects/{project}`

Remove the entry and answer `204`. An unknown name is `404`, matching
`DELETE /api/deployments/{name}`. It does not consult deployments: every
deployment record carries the repo URL it was created with, so a live deployment
keeps being polled and redeployed after its project is removed. Only re-driving a
record that predates the project URL needs the entry, and such a record is honestly
recorded stopped.

Mutations are logged with the caller's login when identity injection is on, as
the deployment mutations are.

## Resuming a stopped deployment

```
POST /api/deployments/{name}/resume
```

Brings a `stopped` deployment back up through the same path a create uses,
reusing its record, its port block, and its node state, so its URL does not
change. It responds `200` with the deployment in state `building` before the
work starts, exactly like redeploy, and progress arrives over `/api/events`.

This is the deliberate revival the expiry reaper makes necessary: expiry stops a
temporary deployment without deleting it, and this is how the user brings it
back. It also resumes a deployment stopped by an explicit `stop`. A temporary
deployment resumed after its expiry gets a fresh window from its `ttl_days`.

- `404` when the deployment does not exist.
- `409` when it is not `stopped` (a live, building, starting, or failed
deployment is never resumed by this endpoint).

## Logs

```
GET /api/deployments/{name}/logs?stream=app&follow=1&tail=200
```

- `stream` is `app` or `build`. Default `app`.
- `tail` is a number of historical lines to send first. Default `200`.
- `follow=1` keeps the response open as `text/event-stream` and appends lines as
  they arrive from `journalctl -f`.

Without `follow`, responds `text/plain` with the tail.

The application stream reads the unit's current invocation while it is running.
Once the unit has stopped it reads by unit name instead — the same lines
`journalctl -u <unit>` still holds — so a failed deployment's log is readable
after the fact. The build stream is a plain file and does not depend on the unit
at all. This is still only the current-or-last output of one unit: no history,
no search, no storage.

## Events

```
GET /api/events
```

`text/event-stream`. One event per state transition, plus a heartbeat comment
every 20s so intermediaries do not close an idle connection.

```
event: transition
data: {"name":"dashboard-staging","state":"live","url":"https://...","commit":"a1b2c3d","at":"2026-01-01T00:05:00Z"}

event: removed
data: {"name":"dashboard-staging"}
```

The stream is best-effort and a client that misses events must still converge,
because it may connect at any time. The contract is: **events are a
notification, `/api/deployments` is the truth.** A client may treat an event as
"refetch now" and be correct.

## Identity

`GET /api/me`:

```json
{"login": "someone@example.com", "name": "Someone", "authenticated": true}
```

Only meaningful when the node was started with identity injection. When it was
not, responds `{"login": "", "authenticated": false}`.

**Security requirement:** the daemon must only read identity headers when the
node is configured to inject them, because the node strips client-supplied
copies only in that case. Reading them unconditionally lets any tailnet peer
forge a login. Record the caller on mutating actions when identity is on, and
record nothing when it is off.

## Errors

```json
{"error": {"code": "not_found", "message": "no deployment named \"foo\""}}
```

| Status | Code | When |
|---|---|---|
| 400 | `bad_request` | Malformed JSON, missing required field (`project`) |
| 404 | `not_found` | Unknown deployment or project |
| 409 | `conflict` | Name already in use, or already in the requested state |
| 422 | `invalid` | Well-formed but not deployable — unknown branch, empty `run.command`, relative `run.command[0]`, illegal `run.env`, negative `ttl_days`, bad name |
| 503 | `no_ports` | No contiguous block available |
| 500 | `internal` | Everything else; the message must not leak paths or keys |

## Conventions

- Never return `null` for a list. Empty array.
- All timestamps are RFC 3339 UTC.
- Field names are snake_case.
- Mutating endpoints are idempotent where it is meaningful: `stop` on a stopped
  deployment is `200`, not an error. `restart` on a stopped one is `409`, and so
  is `resume` on anything that is not stopped.
- No endpoint blocks on a build.

## The UI's needs

The React application ([06-ui.md](06-ui.md)) requires that every one of these
exists. If an endpoint is added for the API's sake and the UI cannot use it,
it is probably the wrong endpoint.

1. A list that can be polled or invalidated cheaply.
2. A way to enumerate projects and refs.
3. A way to create a deployment without blocking.
4. Per-deployment logs, both build and application, streamable.
5. A state-change stream so the list updates without polling every row.
6. Enough detail on failure to show a human what went wrong.
