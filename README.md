# tailsite

**Turn a repository and a branch into a URL on your tailnet.**

tailsite builds an app, runs it as a local process on an allocated port, and
publishes it as its own node on your tailnet at
`https://<name>.<tailnet>.ts.net`. It keeps deployments rebuilt as the branch
moves, and serves a web UI for managing them. Branch previews, internal tools,
and staging services — without containers, a scheduler, or an ingress layer.

## The one rule

**A deployment's only job is to be a local port.** Everything tailsite does sits
on top of that single idea:

- it **builds** a repository at a ref into a release (a kept checkout on disk);
- it **runs** that release as a process, bound to a stable block of local ports;
- it **publishes** the port on the tailnet as a node, with its own hostname and
  TLS certificate.

It is not a PaaS, and it does no ingress work. On a tailnet the hostname, the
certificate, the reverse proxy, and the access control list already exist. What
is left is a build, a process, and a node — which is why tailsite is one binary
and one config file.

## How it works

Each deployment is two `systemd --user` units: the application, and a
[`tssp`](https://github.com/drewlyton/tssp) node that fronts it. systemd is the
supervisor, so memory/CPU/task limits, restart-on-failure, and journald logs all
come for free.

Two things are stable for the life of a deployment:

- **The node.** Created once, with its own state directory, and never touched by
  a rebuild — which is what keeps the URL stable.
- **The port block.** Allocated once from a persisted pool and reused by every
  release.

A rebuild is **build-then-swap**: tailsite builds the new commit first and only
restarts the application once the build succeeds, so a failed build never takes
down a working release. Tracked branches are polled with `git ls-remote` and
rebuilt when the ref moves.

The URL is **read from the node, never predicted** — the node reports it on
startup and tailsite persists and reuses it everywhere.

## Requirements

- Linux with `systemd --user`, and **`Linger=yes`** for the service user
  (`loginctl enable-linger <user>`). Without it, units die at logout and do not
  start at boot; tailsite refuses to run rather than appear healthy.
- [`tssp`](https://github.com/drewlyton/tssp) **v0.4.0 or later** on `PATH`.
- `git`.
- A tailnet with **MagicDNS and HTTPS certificates enabled**, so node URLs are
  `https`. Without them `tssp` silently falls back to plain HTTP on port 80.
- A reusable Tailscale auth key that may register nodes, in a file with mode
  `0600`.
- A tailnet ACL that grants access to the tag your deployments carry. Without
  it, deployments come up and nobody can reach them.
- Go to build. Node only to build the web UI.

At startup tailsite verifies `Linger`, that `tssp` is on `PATH`, and that the
state directory is writable. It fails loudly if any of them is wrong.

No container runtime is required, and none is used.

## Install

```sh
make build      # build the web UI, then the binary with it embedded
install -m 0755 bin/tailsite /usr/local/bin/tailsite
```

`make build` produces `bin/tailsite`: a single binary with the UI embedded.

To run the daemon at boot, install it as a systemd **user** unit:

```sh
tailsite service install     # writes and enables ~/.config/systemd/user/tailsite.service
```

## Configure

tailsite reads two files.

**`tailsite.toml`** — host and operator settings. Copy the example and edit it:

```sh
cp tailsite.toml.example tailsite.toml
```

```toml
state_dir     = "/var/lib/tailsite"     # everything below lives here
listen        = "127.0.0.1:8080"        # where the daemon serves the API and UI
ui_name       = "tailsite"              # the daemon's own node name
auth_key_file = "/etc/tailsite/authkey" # reusable key, mode 0600
tag           = "tag:preview"           # ACL tag applied to deployment nodes
poll_interval = "30s"

[defaults.build]
command = ["npm", "ci"]                 # argv, never a shell string

[defaults.run]
ports = 1
```

The config path is `-config <path>`, else `$TAILSITE_CONFIG`, else
`./tailsite.toml`. Parsing is strict: an unknown key is a fatal error naming the
key. The full reference is [docs/04-config.md](docs/04-config.md).

**`<state_dir>/repos.json`** — the repository list, with optional per-repo
build/run overrides. Manage it with the CLI:

```sh
tailsite repo add dashboard git@github.com:example/dashboard.git
tailsite repo ls
tailsite repo rm dashboard
```

The config's `[defaults.*]` is the fallback; a repo's `repos.json` entry
overrides it; a create request can override that again. There are no declared
deployments in either file — every deployment is created on demand.

## Use it

```sh
# deploy the default branch of "dashboard"; prints the public URL
tailsite up dashboard

# deploy a branch
tailsite up dashboard feature/new-nav

# a preview that cleans itself up after 3 days
tailsite up dashboard --temporary --days 3 --name nav-preview

tailsite ls                  # NAME  STATE  URL
tailsite open nav-preview    # print the stored URL
tailsite down nav-preview    # stop it; the record, port block, and URL are kept
tailsite resume nav-preview  # bring it back at the same URL
```

| Command | What it does |
|---|---|
| `up <repo> [branch] [--name N] [--temporary] [--days N]` | Build and deploy; print the URL |
| `ls` | List deployments with state and URL |
| `open <name>` | Print a deployment's stored URL |
| `down <name>` | Stop the app and node (keeps the record, port block, and URL) |
| `resume <name>` | Revive a stopped deployment at the same URL |
| `build <repo> <ref> <dir>` | Build a release into `<dir>` without deploying |
| `repo add\|ls\|rm` | Manage the repository list |
| `serve` | Run the daemon (API + UI) on its own node |
| `service install\|uninstall` | Manage the daemon's systemd user unit |

`branch` defaults to the repository's default branch. The derived name is the
repo slug on the default branch (`dashboard`) and `<repo>-<branch>` otherwise
(`dashboard-feature-new-nav`); `--name` overrides it. The name becomes the URL
label, so it must be a clean DNS label.

Run the daemon to reach the web UI:

```sh
tailsite serve   # API + UI at https://<ui_name>.<tailnet>.ts.net
```

## The web UI

`tailsite serve` publishes the daemon itself as a node and serves a React
application there, so most of the time you never touch the CLI:

- **Deployments** — a list with live state, URL, and commit, updated over SSE.
- **New deployment** — pick a repo and a branch (searchable across all remote
  heads), override the build and run commands and the environment, set a name,
  and choose whether the node is ephemeral or the deployment is temporary.
- **Deployment detail** — build and application logs, and the actions: restart,
  redeploy, resume, stop, delete.

Access is the tailnet ACL; the daemon has no tokens, sessions, or users.

## Deployments in detail

### Build and run

`build.command` runs in the checkout and produces a release. The release is the
**kept checkout**, `<state_dir>/builds/<repo>/<commit>`, and `run.command` runs
with that directory as its working directory. Both are argv arrays, never shell
strings — if you truly need a shell, say `["/bin/sh", "-c", "..."]` explicitly.

`run.command` supports placeholders, substituted when the unit is started:

| Placeholder | Value |
|---|---|
| `${PORT0}` … `${PORTn-1}`, `${PORT}` | The deployment's stable port block |
| `${DATA}` | A per-deployment data directory that survives every release |
| `${PUBLIC_URL}` | The node's URL, read from the node |
| `${RELEASE}` | The release root — the parent of the checkout |
| `${SRC}` | The checkout itself — the working directory |

A build's `-o ../bin` output lands in `${RELEASE}`; run it as `${RELEASE}/bin`.
systemd does not resolve a relative first argument against the working
directory, so `../bin` is refused at creation.

### Configuration vs secrets

- **`run.env`** is non-secret configuration — a `NAME=value` map per repo or per
  create request, passed to the unit as `Environment=`. It is visible in
  `systemctl show` and echoed in the deployment record, so it is not the place
  for anything secret.
- **Secrets** go in `<state_dir>/deployments/<name>/env` (mode `0600`) and are
  applied by systemd via `EnvironmentFile=`. They never appear in config, in a
  unit file, or in `ExecStart`.

### Ephemeral and temporary

Two independent knobs, easy to confuse:

- **`ephemeral`** (default true) is a **node** property: the tailnet reaps an
  ephemeral node when it goes offline. Good for previews.
- **`temporary`** (default false) is a **deployment lifetime**: a temporary
  deployment is stopped automatically when its TTL expires (`--days`, default
  7). Expiry **stops, never deletes** — `resume` brings it back at the same URL
  with a fresh window. Non-temporary deployments are brought back after a
  reboot; temporary ones are not.

## HTTP API

The daemon exposes a JSON API and an SSE event stream on its own node under
`/api`: list and create deployments; restart, redeploy, resume, stop, and
delete; stream build and application logs; list repos and refs. It is what the
UI uses, so anything the UI can do is scriptable. See
[docs/05-api.md](docs/05-api.md).

## Development

```sh
make build      # web UI, then the binary with it embedded
make test       # Go tests — no Node needed
make test-race  # the same under the race detector
make vet        # both build tags
make dev        # Vite with hot reloading + the daemon in dev mode
```

`go build ./...` and `go test ./...` work on a machine with **no Node
installed**; the frontend build is a prerequisite for shipping, never for
compiling or testing the Go side.

```
cmd/tailsite/   the CLI and the daemon
internal/       config, repos, store, units, nodes, build, reconcile, api, web
web/            the React application
hack/e2e/       an end-to-end harness
```

## Reference

| Doc | Contents |
|---|---|
| [docs/04-config.md](docs/04-config.md) | The full config reference |
| [docs/05-api.md](docs/05-api.md) | The HTTP API |
| [docs/02-architecture.md](docs/02-architecture.md) | The shape, and why it is this shape |
| [docs/03-runtime.md](docs/03-runtime.md) | systemd units, node lifecycle, startup order |

## License

MIT. See [LICENSE](LICENSE).
