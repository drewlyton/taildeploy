# Testing

The design exists to make one thing testable: **almost all of this can be
verified without a tailnet and without systemd.** Protect that.

## Testable with nothing installed

| Package | What to test |
|---|---|
| `internal/naming` | Table tests. Truncation at 63 characters, two long refs sharing a prefix staying distinct, mixed case, dots, underscores, slashes, empty input. Includes a corpus scan behind an environment variable — see below. |
| `internal/config` | Parsing, defaults, strict unknown-key rejection, every config validation error in [04-config.md](04-config.md). |
| `internal/spec` | The shared `Build`/`Run` value types and the merge that layers them (`MergeBuild`/`MergeRun`/`MergeEnv`). |
| `internal/deploy` | The creation receiver: branch defaulting, name derivation (project alone on the default branch, `<project>-<branch>` otherwise), request-over-project-fallback merge, ephemeral default, the temporary lifetime and its 7-day default, every rejection, and that a rejected request writes no record and allocates no port block. |
| `internal/ports` | Allocation, reuse by name across restarts, exhaustion, release, and that a block never moves for an existing deployment. |
| `internal/store` | Atomic writes, terminal-state authority, re-read-before-write, concurrent access under `-race`, and that `build`/`run`/`ephemeral` and `temporary`/`ttl_days`/`expires_at` round-trip. A record written before the expiry fields existed must read as persistent. |
| `internal/build` | Marker behaviour: an interrupted build is not reused; a completed one is. |
| `internal/fsutil` | The atomic write (content round-trips, no temp file left behind) and the writable-dir check. |
| `internal/reconcile` | Every invariant in [07-reconciler.md](07-reconciler.md), with fakes. Especially: a failed build leaves the running release alone, a queued older commit is superseded, the record's build/run win over the config fallback, the TTL reaper stops an expired temporary record through the per-name slot (and a converge stops rather than rebuilds it), `Resume` revives a stop and renews the expiry, and `Recover` brings a persistent deployment back while recording a temporary one `stopped`. |

The corpus scan is worth keeping and extending:

```sh
git for-each-ref --format='%(refname:short)' refs/remotes/origin/ > /tmp/branches.txt
NAMING_CORPUS=/tmp/branches.txt go test ./internal/naming -run Corpus -v
```

It reduces a real repository's branch names through `NodeName` and reports how
many need truncation and whether any collide. It takes a **path**, not a
committed fixture, because a real repository's branch names do not belong in
this repository. Committed fixtures must be synthetic.

## Faking the seams

Two interfaces are the whole reason the system is testable:

```
internal/units    systemd-run, systemctl, journalctl
internal/nodes    node lifecycle and journal reading
```

Both must be interfaces with a real implementation and a fake. Tests use the
fake; there is no build tag and no network.

`internal/git` shells out to `git` — use a real temporary repository rather than
faking it, since `git` is cheap and its behaviour is the thing under test. That
includes the default-branch read (`ls-remote --symref HEAD`), which must be
tested against a real remote, including one whose `HEAD` is unborn.

## Testable with a tailnet but no repository

`hack/spike/` is a shell harness that brings up a real deployment using
`tssp` directly, with no `taildeploy` code involved. Use it to validate the
runtime assumptions changed underneath you:

- the node comes up and reports `ready:`
- the URL is unchanged when the backend behind the node changes
- `systemctl --user is-active` and the journal are readable
- the application binds its port block without collisions

It doubles as the executable specification for the command lines in
`internal/units`. **When you change a unit's command line, change the harness
too**, or the two will drift and the harness will stop being evidence.

## Needs a real tailnet

Only reachability. Specifically: that a URL served by a node is reachable from
another device. This cannot be verified on the host running the node — a host
usually cannot resolve or reach its own tsnet node — and it cannot be verified
in CI.

Do not build a fake for it. Verify it by hand, from a second device, and note
that you did.

## What not to test

- `tssp` internals. It has its own suite, including a tagged real-tailnet test.
- `systemd` behaviour. It either works on the box or the box is wrong.
- The embed plumbing beyond "the binary serves a page".

## Requirements

- `go test ./...` passes with **no Node installed**. The frontend build is never
  a prerequisite for the Go tests.
- `go test -race ./...` passes, and the reconciler and store tests are run under
  it.
- `go vet ./...` is clean.
- Every test is deterministic. No sleeps used as synchronisation; use channels
  or a fake clock.

## Manual acceptance

Before calling any phase done, do it by hand in a browser at the tailnet URL.
The UI is the product for most users and it is not covered by these tests; see
[06-ui.md](06-ui.md) for what must work.
