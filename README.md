# taildeploy

Deploy an internal tool to your tailnet.

`taildeploy` is a single binary you run on one always-on machine. Point it at a
repository and a branch and it builds the app, runs it, and publishes it as its
own node on your tailnet at `https://<name>.<tailnet>.ts.net`. It keeps the
deployment up to date as the branch moves.

It is not a PaaS and it does not do ingress. On a tailnet the name, the TLS
certificate, the reverse proxy, the access control, and the absence of a public
path are already provided by the network. What is left for this tool is a build,
a process, and a node — which is why it can be one binary and a config file.

## Status

Pre-code. The design and the MVP scope are settled; see [docs/](docs/). The node
layer is being extracted from [tssp](https://github.com/drewlyton/tssp) into a
library this project imports; see [docs/node-contract.md](docs/node-contract.md)
for the interface it must provide.

## Relationship to tssp

`tssp` stays the standalone "publish this port right now" tool. Its node logic —
hostname sanitization and state reuse, HTTPS planning, tag verification, identity
injection, the reverse proxy — is being extracted into a library that both the
tssp CLI and this project import, so there is one implementation rather than two.

`taildeploy` is the supervisor that tssp's subprocess contract was designed for,
except that it wants to be in-process and hold many nodes, so it consumes the
library rather than driving the binary.

## Layout

```
cmd/taildeploy/      CLI entry point
internal/config/     taildeploy.toml, detection, validation
internal/git/        mirror cache, ref resolution, checkout
internal/build/      build a checkout into a release
internal/run/        launch a child process on an allocated port block
internal/release/    the swappable handler: a directory or a live child
internal/store/      deployment records on disk
internal/api/        JSON API
internal/reconcile/  desired commit -> live, on a poll
internal/naming/     node names, derived from repo and ref
```

## Documentation

| Doc | Contents |
|---|---|
| [docs/mvp.md](docs/mvp.md) | What v1 is, what is deliberately cut, the config and API |
| [docs/design.md](docs/design.md) | Why the tool has this shape |
| [docs/node-contract.md](docs/node-contract.md) | The node interface this project needs from tssp |
| [docs/derisk.md](docs/derisk.md) | Open risks and how each gets validated |

## License

MIT. See [LICENSE](LICENSE).
