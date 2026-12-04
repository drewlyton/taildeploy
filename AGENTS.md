# Working on taildeploy

Conventions and constraints for anyone, human or agent, changing this repo.

## What this is

A single binary that builds a repository at a ref and publishes it as its own
node on a tailnet. Read [docs/mvp.md](docs/mvp.md) before changing scope and
[docs/node-contract.md](docs/node-contract.md) before touching anything that
talks to the node layer.

## Hard constraints

These are the load-bearing decisions. Changing one is a design change, not an
implementation detail.

- **One binary.** No second process to install, no daemon plus a CLI that is
  really a client of a separate service.
- **No containers in v1.** The isolation tier is `exec`. Containers and
  `systemd-run` are later tiers behind the same interface, not the architecture.
- **No log scraping.** Readiness is a TCP accept probe on an allocated port.
  If you find yourself parsing a child's stderr to learn what happened, stop.
- **The node is stable, the thing behind it moves.** A node comes up once per
  deployment and outlives every rebuild, so the URL is stable. Rebuilds swap
  what the handler points at.
- **Never guess a URL.** The control server may suffix a name collision, so the
  node's DNS name is read back after it comes up and used everywhere, including
  the child's `PUBLIC_URL`.
- **Do not duplicate the node layer.** Hostname reuse, HTTPS planning, tag
  verification, identity injection, and the reverse proxy come from tssp. Do not
  reimplement them here, and do not copy the proxy into this repo.

## Tests

```sh
go build ./...
go test ./...
go vet ./...
```

Prefer table-driven tests at package boundaries. `internal/naming` has a corpus
scan behind an environment variable that reduces a real list of branch names
through the naming function and reports truncation and collisions; use it before
trusting the scheme with a new repository:

```sh
git for-each-ref --format='%(refname:short)' refs/remotes/origin/ > /tmp/branches.txt
NAMING_CORPUS=/tmp/branches.txt go test ./internal/naming -run Corpus -v
```

## Do not commit

- **Real branch names from a private repository.** The corpus scan takes a file
  path for exactly this reason. Committed fixtures must be synthetic.
- **Internal hostnames, clone URLs, or paths.** Example configs in this repo use
  placeholders. Keep real values in a gitignored local file.
- **Auth keys or node state.** Anything under a state directory.

## Commits

One logical change per commit. `cmd/taildeploy: <summary>` for the binary,
`<package>: <summary>` for an internal package, `docs: <summary>` for
documentation. Describe why in the body when the change is not obvious.
