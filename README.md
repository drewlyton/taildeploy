# taildeploy

Deploy internal tools and preview environments to your tailnet.

Point `taildeploy` at a repository and a branch. It builds the app, runs it as
a local process on an allocated port, and publishes it on your tailnet at its
own address, `https://<name>.<tailnet>.ts.net`. It keeps deployments rebuilt as
the branch moves, and ships a web UI so this can be done from a browser.

It is not a PaaS and it does no ingress work. On a tailnet the hostname, the TLS
certificate, the reverse proxy, and the access control list already exist. What
is left for this tool is a build, a process, and a node — which is why it is one
binary and a config file.

## Status

**Alpha. Phases 0–4 done.** A `process` deployment comes up on a real tailnet
node, the daemon serves the JSON and SSE API on its own node, the reconciler
keeps tracked branches rebuilt, and the rebuilt UI drives it from a browser.
The first real tailnet run and Phase 6 hardening are ahead. See
[docs/00-status.md](docs/00-status.md) for exactly where things are.

## Documentation

The docs are the specification and the work plan.

| Doc | Contents |
|---|---|
| [docs/00-status.md](docs/00-status.md) | Where the work is. Start here. |
| [docs/01-plan.md](docs/01-plan.md) | Phases and exit criteria |
| [docs/02-architecture.md](docs/02-architecture.md) | The shape, and why it is this shape |
| [docs/03-runtime.md](docs/03-runtime.md) | systemd units, node lifecycle, startup order |
| [docs/04-config.md](docs/04-config.md) | The config reference |
| [docs/05-api.md](docs/05-api.md) | The HTTP API |
| [docs/06-ui.md](docs/06-ui.md) | The React application |
| [docs/07-reconciler.md](docs/07-reconciler.md) | The keep-up-to-date loop |
| [docs/08-testing.md](docs/08-testing.md) | Test strategy |
| [docs/09-decisions.md](docs/09-decisions.md) | Settled decisions and why |
| [docs/10-spikes.md](docs/10-spikes.md) | Measured results |
| [docs/handoff.md](docs/handoff.md) | Self-contained brief for a fresh agent |

## Prerequisites

- Linux with systemd, `systemd --user` working, and
  **`Linger=yes`** for the service user. Without it, units die at logout and do
  not start at boot. `taildeploy` refuses to run rather than appear healthy.
- [`tssp`](https://github.com/drewlyton/tssp) v0.4.0 or later, on `PATH`.
- `git`.
- A tailnet with **MagicDNS and HTTPS certificates both enabled**. Without them
  `tssp` falls back to plain HTTP and your URLs will not be `https`.
- A reusable auth key that may register nodes, in a file with mode `0600`.
- A tailnet ACL granting access to the tag your deployments carry. Without it
  the deployments come up and nobody can reach them.
- Go to build. Node only to build the frontend.

No container runtime is required, and none is used.

## Building

```sh
make build          # frontend, then the binary with it embedded
make test           # Go tests; needs no Node
make dev            # Vite with hot reloading + the daemon in dev mode
```

`go build ./...` and `go test ./...` work on a machine with **no Node
installed**. The frontend build is a prerequisite for shipping, never for
compiling or testing.

## Getting started

```sh
cp taildeploy.toml.example taildeploy.toml
$EDITOR taildeploy.toml          # your state dir, auth key path, tag
taildeploy repo add <name> <url> # repositories live in <state_dir>/repos.json
make build
./bin/taildeploy up <repo> [branch]
```

`taildeploy.toml` is host settings only; the repository list is
`<state_dir>/repos.json`, managed with `taildeploy repo add|ls|rm`.

It prints the URL the deployment is reachable at. `taildeploy ls` lists what is
up and `taildeploy down <name>` takes it away. `taildeploy serve` runs the
daemon (API and UI) on its own node. The branch defaults to the repository's
default branch; a create also takes its own build/start commands, a name, and an
ephemeral flag — see [docs/05-api.md](docs/05-api.md).

## Layout

```
cmd/taildeploy/       CLI and daemon
internal/config/      TOML host settings and build/run defaults
internal/repos/       the repository list (repos.json)
internal/spec/        the shared Build/Run value types and their merge
internal/naming/      repo + branch -> node name
internal/git/         ref resolution; shallow fetch of one ref
internal/build/       build command -> release
internal/ports/       a stable port block per deployment
internal/fsutil/      the atomic file write and writable-dir check
internal/units/       transient systemd unit control, readiness probe, listener discovery
internal/nodes/       node lifecycle and journal reading
internal/store/       deployment records (build/run/ephemeral included)
internal/lockfile/    the advisory file lock the state stores share
internal/deploy/      the one creation receiver (request -> record)
internal/reconcile/   the keep-up-to-date loop
internal/events/      the SSE fan-out hub
internal/jobs/        the per-name serialized job runner
internal/api/         HTTP JSON and SSE
internal/web/         the embedded UI, and the dev proxy
web/                  the React application
hack/spike/           a shell harness that proves the runtime shape
```

## Working on this

Read [AGENTS.md](AGENTS.md) first — it lists the constraints that are easy to
violate by accident, and what must never be committed.

## License

MIT. See [LICENSE](LICENSE).
