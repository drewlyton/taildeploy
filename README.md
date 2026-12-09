# taildeploy

Easily deploy internal services and secure branch previews on your tailnet.

Taildeploy builds a project from a project and a ref and runs the result as a
local process on a port, and publishes that port as its own
node on your tailnet. From there, the app is reachable at
`https://<name>.<tailnet>.ts.net`.

As the branch moves, taildeploy keeps the deployment up-to-date.

## How it works

Each deployment is two `systemd --user` units, the application and a `tssp` node
in front of it. systemd is the supervisor, so memory and CPU limits,
restart-on-failure, and journald logs all come for free.

[`tssp`](https://github.com/drewlyton/tssp) does the tailnet side of the work. It
registers the node under the deployment's name, terminates TLS for it, and
proxies to the app's loopback port. taildeploy launches it with flags, roughly:

## Requirements

- Linux with `systemd --user`, and linger enabled for the service user
  (`loginctl enable-linger <user>`). Without it the units die at logout and are
  not started at boot, so taildeploy refuses to run rather than appear healthy.
- [`tssp`](https://github.com/drewlyton/tssp) v0.4.0 or later on `PATH`.
- `git`.
- A tailnet with MagicDNS and HTTPS certificates enabled, so that node URLs are
  `https`. Without them `tssp` quietly falls back to plain HTTP on port 80.
- A reusable Tailscale auth key, in a file with mode `0600`.
- An ACL that grants access to the tag your deployments carry. Deployments come
  up without it; nobody can reach them.
- Go to build the daemon, Node only to build the web UI.

At startup taildeploy checks linger, that `tssp` is on `PATH`, and that the state
directory is writable. If any of those is wrong it exits with an error instead
of starting.

No container runtime is required, and none is used.

## Install

```sh
make build      # build the web UI, then the binary with it embedded
install -m 0755 bin/taildeploy /usr/local/bin/taildeploy
```

`make build` produces `bin/taildeploy`, a single binary with the UI embedded. To
run the daemon at boot, install it as a systemd **user** unit:

```sh
taildeploy service install     # writes and enables ~/.config/systemd/user/taildeploy.service
systemctl --user start taildeploy.service
```

`service install` writes and enables the unit but does not start it — if a
`taildeploy serve` is already running from a terminal, starting it here would
collide on the listen address. With `Linger=yes` the unit also starts at boot.

## Update

`service install` bakes the **absolute path of the binary** it was run from into
the unit's `ExecStart`, and the daemon serves the UI embedded in that binary.
Pulling the repository changes nothing until you rebuild, replace that binary,
and restart the unit:

```sh
git pull
make build
install -m 0755 bin/taildeploy /usr/local/bin/taildeploy   # the same path you installed to
systemctl --user restart taildeploy.service
```

Replace the binary at whatever path the unit names (or re-run `taildeploy service
install` from a new location to point the unit at it). Restarting the daemon
leaves the deployments alone — they are their own units — and it re-drives them
from their records.

## Configure

taildeploy reads two files.

**`taildeploy.toml`** holds the host and operator settings. Copy the example and
edit it:

```sh
cp taildeploy.toml.example taildeploy.toml
```

```toml
state_dir     = "/var/lib/taildeploy"     # everything below lives here
listen        = "127.0.0.1:8080"        # where the daemon serves the API and UI
ui_name       = "taildeploy"              # the daemon's own node name
auth_key_file = "/etc/taildeploy/authkey" # reusable key, mode 0600
tag           = "tag:preview"           # ACL tag applied to deployment nodes
poll_interval = "30s"

port_block = 16                         # loopback ports every deployment reserves
```

The config path is `-config <path>`, else `$TAILDEPLOY_CONFIG`, else
`./taildeploy.toml`. Parsing is strict: an unknown key is a fatal error naming the
key. The full reference is [docs/04-config.md](docs/04-config.md).

**`<state_dir>/projects.json`** is the project list: each project's build, run
(its `run.command` is required for a project to be deployable), and lifecycle
defaults. Manage it with the CLI:

```sh
taildeploy project add dashboard git@github.com:example/dashboard.git
taildeploy project ls
taildeploy project rm dashboard
```

A project's `build` and `run` are what a create resolves against, and a create
request can override either. The host's `[defaults.run]` supplies only the health
path, and `port_block` sizes the port block every deployment reserves; there is
no host build or run command. Neither file declares deployments; every
deployment is created on demand.

## Use it

```sh
# deploy the default branch of "dashboard"; prints the public URL
taildeploy up dashboard

# deploy a branch
taildeploy up dashboard feature/new-nav

# a preview that cleans itself up after 3 days
taildeploy up dashboard --temporary --days 3 --name nav-preview

taildeploy ls                  # NAME  STATE  URL
taildeploy open nav-preview    # print the stored URL
taildeploy down nav-preview    # stop it; the record, port block, and URL are kept
taildeploy resume nav-preview  # bring it back at the same URL
```

| Command                                                  | What it does                                                  |
| -------------------------------------------------------- | ------------------------------------------------------------- |
| `up <project> [branch] [--name N] [--temporary\|--no-temporary] [--days N]` | Build and deploy; print the URL |
| `ls`                                                     | List deployments with state and URL                           |
| `open <name>`                                            | Print a deployment's stored URL                               |
| `down <name>`                                            | Stop the app and node (keeps the record, port block, and URL) |
| `resume <name>`                                          | Revive a stopped deployment at the same URL                   |
| `build <project> <ref> <dir>`                               | Build a release into `<dir>` without deploying                |
| `project add\|ls\|rm`                                       | Manage the project list                                    |
| `serve`                                                  | Run the daemon (API + UI) on its own node                     |
| `service install\|uninstall`                             | Manage the daemon's systemd user unit                         |

`branch` defaults to the remote's default branch. The derived name is the
project slug on the default branch (`dashboard`) and `<project>-<branch>` otherwise
(`dashboard-feature-new-nav`); `--name` overrides it. The name becomes the URL
label, so it has to be a clean DNS label.

To reach the web UI, run the daemon:

```sh
taildeploy serve   # API + UI at https://<ui_name>.<tailnet>.ts.net
```

## The web UI

`taildeploy serve` publishes the daemon itself as a node and serves a React
application there, so most of the time you never touch the CLI.

- **Deployments** — the home screen — is a list with live state, URL, and
  commit, updated over SSE, with a project filter, a fuzzy search over
  deployment name and branch, and a **New deployment** button.
- **Projects** lists the projects; each one opens its own screen of that
  project's deployments, with **Configure** leading to the project editor.
- **New deployment**, from the Deployments screen or a project's screen, opens
  a dialog to pick a project and a branch (searchable across all remote heads),
  override the build and run commands and the environment, set a name, and
  choose whether the node is ephemeral or the deployment is temporary.
- **Deployment detail** shows build and application logs, and the actions:
  restart, redeploy, resume, stop, delete.

Access is the tailnet ACL. The daemon has no tokens, sessions, or users.

## Deployment model

### Build and run

`build.command` runs in the checkout and produces a release. The release is the
kept checkout, `<state_dir>/builds/<project>/<commit>`, and `run.command` runs with
that directory as its working directory. Both are argv arrays, never shell
strings. If you really need a shell, say `["/bin/sh", "-c", "..."]`.

`run.command` takes placeholders, substituted when the unit is started:

| Placeholder                          | Value                                                       |
| ------------------------------------ | ----------------------------------------------------------- |
| `${PORT0}` … `${PORTn-1}`, `${PORT}` | The deployment's stable port block                          |
| `${DATA}`                            | A per-deployment data directory that survives every release |
| `${PUBLIC_URL}`                      | The node's URL, read from the node                          |
| `${RELEASE}`                         | The release root, the parent of the checkout                |
| `${SRC}`                             | The checkout itself, the working directory                  |

A build's `-o ../bin` output lands in `${RELEASE}`, so you run it as
`${RELEASE}/bin`. systemd does not resolve a relative first argument against the
working directory, so `../bin` is refused at creation.

### Configuration vs secrets

**`run.env`** is non-secret configuration: a `NAME=value` map per project or per
create request, passed to the unit as `Environment=`. It shows up in
`systemctl show` and in the deployment record, so it is not the place for
anything secret.

Secrets go in `<state_dir>/deployments/<name>/env` (mode `0600`) and are applied
by systemd via `EnvironmentFile=`. They never appear in config, in a unit file,
or in `ExecStart`.

### Ephemeral and temporary

These are two independent knobs, easy to confuse.

**`ephemeral`** (default true) is a node property: the tailnet reaps an
ephemeral node when it goes offline. Good for previews.

**`temporary`** (default false) is a deployment lifetime: a temporary deployment
is stopped automatically when its TTL expires (`--days`, default 7). Expiry
stops it, never deletes it, and `resume` brings it back at the same URL with a
fresh window. Non-temporary deployments are brought back after a reboot;
temporary ones are not.

Both can also be declared as a project's defaults — `ephemeral`, `temporary`,
and `ttl_days` in `projects.json` — so a preview project does not repeat them on
every create. A request overrides the project; `--no-temporary` turns off a
project that defaults to temporary.

## HTTP API

The daemon exposes a JSON API and an SSE event stream on its own node under
`/api`: list and create deployments; restart, redeploy, resume, stop, and
delete; stream build and application logs; list projects and refs. It is what the
UI uses, so anything the UI can do is scriptable. See
[docs/05-api.md](docs/05-api.md).

## Development

```sh
make build      # web UI, then the binary with it embedded
make test       # Go tests, no Node needed
make test-race  # the same under the race detector
make vet        # both build tags
make dev        # Vite with hot reloading + the daemon in dev mode
```

`go build ./...` and `go test ./...` work on a machine with no Node installed.
The frontend build is a prerequisite for shipping, never for compiling or
testing the Go side.

```
cmd/taildeploy/   the CLI and the daemon
internal/       config, projects, store, units, nodes, build, reconcile, api, web
web/            the React application
hack/e2e/       an end-to-end harness
```

## License

MIT. See [LICENSE](LICENSE).
