# Working on taildeploy

Conventions and constraints for anyone — human or agent — changing this
repository. Read [docs/02-architecture.md](docs/02-architecture.md) before
making a structural change, and [docs/00-status.md](docs/00-status.md) to find
out where the work is.

## What this is

A single Go binary that builds a repository at a ref and publishes it as a node
on a tailnet, with a React UI for managing deployments. The specification lives
in [docs/](docs/); this file only carries the rules that are easy to violate by
accident.

## Hard constraints

These are load-bearing. Changing one is a design change and needs an entry in
[docs/09-decisions.md](docs/09-decisions.md).

- **Go for the daemon and CLI; React for the UI.** No other languages.
- **A deployment's only job is to be a local port.** Everything above the port
  is identical for every kind of deployment. If you are special-casing a
  deployment kind above the port, the abstraction is wrong.
- **systemd is the supervisor.** Do not write a process supervisor, a restart
  policy, log capture, log rotation, or a log viewer. `MemoryMax`, `CPUQuota`,
  `TasksMax`, journalled logs, and `Restart=on-failure` all already work.
- **The node is created once and is never touched by a rebuild.** The port block
  is stable per deployment. A rebuild restarts the application only.
- **Never predict a URL.** Read it from the node, persist it, use it everywhere.
- **Build before swap.** A failed build must never take down a working release.
- **No containers.** No runtime is installed and none will be.
- **No webhooks.** A tailnet host cannot receive one. Poll.
- **No database.** JSON files on disk.
- **Never put a secret in argv, in a unit file, or in `ExecStart`.** Use
  `--authkey-file` and `EnvironmentFile=` with mode `0600`.
- **`run.command` is an argv array, never a shell string.**
- **`go build ./...` and `go test ./...` must work with no Node installed.**
  The frontend build is a prerequisite for shipping, never for compiling or
  testing. This is why `internal/web/dist/placeholder.txt` is committed and
  `web/vite.config.ts` has `emptyOutDir: false`.

## Backend dependencies

_one_, for TOML. Prefer the standard library for everything else. This daemon
holds an auth key that can register nodes and shells out to `systemctl`; its
dependency surface is a security property.

Frontend dependencies are the opposite problem: keep them small, and do not add
a component library without recording the decision.

## Tests

```sh
make test          # go test ./...            — no Node needed
make test-race     # go test -race ./...
make vet           # vet for both build tags
```

Prefer table-driven tests at package boundaries. `internal/units` and
`internal/nodes` are interfaces precisely so the orchestrator can be tested with
fakes, without systemd and without a tailnet. Keep it that way.

`internal/naming` has a corpus scan behind an environment variable. Point it at
a real repository's branch names before trusting the scheme with it:

```sh
git for-each-ref --format='%(refname:short)' refs/remotes/origin/ > /tmp/branches.txt
NAMING_CORPUS=/tmp/branches.txt go test ./internal/naming -run Corpus -v
```

## Do not commit

- **Real branch names from a private repository.** The corpus scan takes a path
  for exactly this reason. Committed fixtures must be synthetic.
- **Internal hostnames, clone URLs, tailnet names, or filesystem paths.**
  Example configs use placeholders. Real values go in `local/` or
  `taildeploy.toml`, both gitignored.
- **Auth keys, node state, or anything under a state directory.**

## Commits

One logical change per commit. Prefix with what changed:

```
cmd/taildeploy: <summary>
internal/<package>: <summary>
web: <summary>
docs: <summary>
```

Describe why in the body when it is not obvious. Update
[docs/00-status.md](docs/00-status.md) in the same commit when a phase task
lands.
