# MVP

The goal: open a page on the tailnet, pick a repository and a branch, click
Deploy, and get a link that keeps itself rebuilt as the branch moves.

## Scope

A daemon on one always-on machine. It is itself a node, so the UI is reachable
at `https://<name>.<tailnet>.ts.net` and gated by the tailnet ACL. It serves a
page, a small JSON API, and one node per deployment.

One deployment is: a name, a repo, a branch, a port block, a built release, a
node, and a state directory. The node comes up once and outlives rebuilds, so
the URL is stable for the life of the deployment.

## Deliberately cut

Containers, `systemd-run`, resource caps, build strategy interfaces, Dockerfile
builds, static file serving as a separate runtime, TCP forwards, identity
injection, path routing, webhooks, a publish/artifact entry point, TTL and
reaping, CLI subcommands, rollback, multi-host.

Every one of these is a later tier behind an interface that already exists in
the design, not a rewrite. They are cut because none is needed to prove the
loop.

## Config

```toml
state_dir     = "~/.local/state/taildeploy"
listen        = "localhost:8080"          # the API; the node fronts this
ui_name       = "taildeploy"              # node name for the UI and API
auth_key_file = "~/.config/taildeploy/authkey"
tag           = "tag:dev-preview"         # tag applied to every deployment node
poll_interval = "30s"

[build]
command = "corepack enable && yarn install --frozen-lockfile && yarn build"
output  = "dist"

[[repo]]
name = "design-prototypes"
url  = "git@github.com:example/design-prototypes.git"

[[repo]]
name    = "corp"
url     = "git@git.example.internal:team/corp.git"
ports   = 10
build   = "./tool/go run ./misc/build-panel control/adminhttp/panel && ./tool/go build -o ../app ./cmd/app"
run     = "./app --dir=$DATA --addr=localhost:$PORT0 --port=$PORT1 --url=https://$PUBLIC_URL"
env     = { SOME_FLAG = "false" }
health  = "/"
```

Two runtimes, chosen by whether `run` is set:

- **static** — `build.output` is served from `releases/<sha>/`
- **process** — `run` is executed on an allocated port block and the node proxies
  to `PORT0`

The process runtime exports `DATA` (a per-deployment directory), `PUBLIC_URL`
(the deployment's real URL, read back from the node), and `PORT0..PORTn-1`.

## API

```
GET    /api/repos                     list configured repos
GET    /api/repos/{name}/branches     remote head names
POST   /api/previews {repo, branch}   201 immediately; the build runs async
GET    /api/previews                  list, with state and URL
GET    /api/previews/{id}             one
DELETE /api/previews/{id}             stop and remove
```

`POST` must not block on the build. previewd's equivalent is synchronous and its
own documentation notes it "can take minutes", which is the wrong shape for a
button. Return `201` with state `building` and let the page poll.

## States

```
creating -> building -> starting -> live
                                  -> failed
                any -------------> stopped
```

`stopped` and `failed` are terminal and authoritative: a concurrent stop is
never reversed by a later transition. A build produces an atomic marker, and a
release with no marker is discarded rather than reused.

## Build order

1. `internal/naming` — done, validated against a real repository.
2. Node lifecycle from the tssp library: name, state dir, up, read back DNS
   name, serve a handler.
3. Static runtime end to end: clone, build, symlink flip, node, URL. Behind
   `POST /api/previews`, no UI.
4. The page: repo dropdown, branch dropdown, Deploy, list with URL and state.
5. The poller: resolve tracked branches, rebuild on movement.
6. The process runtime: port block, child, readiness probe, proxy, restart.
7. The corp workload ([docs/corp-devcontrol.md](docs/corp-devcontrol.md)) as
   config, not code.

## Rebuild rules

Worth copying from previewd verbatim; each was bought with a race.

- builds are serialized per deployment, and a newer commit supersedes a queued
  older one
- build and verify before swapping; if the build fails, leave the running
  release up and mark the deployment failed
- a release is complete only when its atomic marker exists
- re-read the record under the lock before every state write, so a URL captured
  from elsewhere is merged rather than clobbered
- the log path takes only the record lock, never the lifecycle lock

## Known limits

Each deployment is a node, so it is a peer in every device's netmap and counts
against the node limit. Twenty deployments is fine; two hundred is not. That is
what TTL and path routing are for later.
