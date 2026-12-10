# Reconciler

"Keep it up to date" is one loop. Model it as desired state versus actual state,
driven by a reconciliation loop — **not** as an event pipeline.

The difference matters. An event pipeline is only correct if every event
arrives; a reconciler converges from whatever state it finds. Webhooks get
dropped, the daemon gets killed mid-build, a machine reboots. A reconciler
survives all of that by construction.

## The loop

```
every poll_interval, for each tracked, pollable deployment:
    remote = git ls-remote <url> <ref>            # the desired commit
    if remote == deployment.commit: continue      # converged
    release = build(remote)                       # may fail
    if build failed: mark failed; leave the running release alone; continue
    stop the application unit
    start the application unit on the SAME ports
    probe readiness; stop at once if the unit has exited
    assert the app is not listening outside its block
    if ready: persist commit, mark live
    else:     mark failed, recording the application's journal tail
```

Readiness is a port probe, not a fixed sleep, and it is liveness-aware: if the
application unit has already stopped, the probe returns immediately instead of
waiting out its timeout and reporting the connection-refused symptom. The
failure recorded then carries the application's journal tail — read by unit name
because a `--collect` transient unit's invocation id is already gone — so the
cause (a bind failure, a bad flag) is on the record, not just the fact that the
port never answered. A unit that is still running but never answers keeps the
plain timeout message.

The desired commit is read with `git ls-remote`; there is no mirror. When a
build is needed, it fetches that one ref, at depth 1, into
`<builds>/<project>/<commit>/src` — a real work tree, with its `.git` left in
place — and records the commit the fetch actually returned. That may differ
from what the poll predicted if the ref moved in between, and that is fine: the
record says what was really checked out (docs/09 "Fetch one ref, shallow; no
mirror").

Only tracked deployments in a state that means "meant to be running" are
polled: `live` and `failed`. `stopped` is a deliberate stop and is never
revived by a poll. `building` and `starting` describe an operation in flight
that the per-name slot already owns, so the poll never races them.

`tracked` means the reconciler follows this deployment's `ref`. Creation sets
it true because a create request always resolves to a branch; nothing sets it
false in v1, where every deployment is a process that tracks its branch.

The build goes through the same "make it live" path creation uses, which
re-resolves the ref. So the scheduled work is "converge this deployment to
whatever its ref points at now", not "build this commit" — a newer commit
supersedes an older queued one even before it runs.

Builds are serialized globally — one at a time across every deployment — so a
push storm that moves many tracked refs on one tick cannot saturate the box.
The per-name slot lets a converge for one deployment swap while another builds.
The loop never recreates the node: it reuses the running one, or restarts the
same unit against the same stable state directory, so the URL does not change.
See [02-architecture.md](02-architecture.md).

## The block is asserted, not trusted

Once the application has answered, its listening sockets have settled, so the
reconciler reads the TCP ports its unit is listening on and fails the
deployment if any is inside another deployment's block, or is outside its own
block and outside the kernel's ephemeral range
(`/proc/sys/net/ipv4/ip_local_port_range`), which nothing could have allocated.
The check goes through the unit's **cgroup**, not its `MainPID`, so a helper the
application spawned counts as part of the unit, and each socket is attributed
by inode, so one deployment's listeners are never read as another's (all units
share the host's network namespace). Anything else outside the block — an
OS-assigned ephemeral port in particular, which several applications bind with
no flag controlling it — is normal and is only logged.

The ephemeral range is the discriminator rather than a floor because
applications legitimately listen on OS-assigned ports well above the
allocator's own range: devcontrol, for instance, binds several such ports while
its flag-controlled ports sit in its block. A floor below the allocation missed
every hardcoded port above it, which is where they actually live.

This is what turns a hardcoded listening port into a named failure instead of a
later symptom. Only one flag is templated from the allocation, so an
application with a fixed port collides with another deployment and the node
never sees it; the check surfaces it at the one moment the cause is visible
rather than as a connection-refused timeout. The enumeration itself is
best-effort: if the unit's sockets cannot be read, the check is skipped and
logged rather than failing a healthy deployment.

## Temporary deployments and the expiry reaper

The poll loop owns the TTL, the same as it owns the ref. On each sweep it lists
the records and, for a temporary one that is past its `expires_at`, schedules
`StopExpired` for that name **through the shared per-name job runner** instead
of a converge. Running behind the slot is the deliberate part: a build or a swap
already in flight for that name finishes first, and the stop then runs against
the state it settled on, so a deployment that was `building` or `starting` when
its deadline passed is stopped after the operation, never interrupted in the
middle of one.

`StopExpired` re-reads the record and does nothing unless it is still temporary,
still expired, and not already stopped (a resume may have renewed it, or a
concurrent action may have taken it down), then takes the ordinary `down` path.
A converge that finds an expired record stops it rather than rebuilding it, so
the poll and the TTL never fight over a ref that moved in the same tick. Most
importantly, expiry **stops, never deletes**: the record, the URL, and the port
block survive, exactly as an explicit stop leaves them, and `Resume` brings the
deployment back with the same URL.

## Release garbage collection

Builds leave a release directory per project and commit, and nothing else
removes one, so a long-lived daemon accumulates them. A separate sweep — not
the poll loop, because it is box-wide rather than per deployment — reclaims
them. It runs once at startup, *before* recovery, to clear what a build killed
by the previous shutdown leaked, and then every `gc.interval`.

A release is deleted only when it is unreachable: no deployment record names it
and no build is producing it. A record names its release through `release` (the
build-on-disk key) as well as `commit`; `release` is set when a build succeeds
and kept when a later build fails, so a deployment still running the previous
release after a failed build keeps it. A release with no `.built` marker is
always collectable — an interrupted or failed build is never reused and is
redone on demand — so a record naming one does not pin it. There is no age
policy: a stopped or failed deployment keeps its release for as long as its
record exists, so a resume or a redeploy reuses it rather than rebuilding.

The sweep holds the global build lock, so no build starts or finishes under it;
a release built but not yet written to its record is protected by the in-flight
reservation, which spans the window between the build writing `.built` and
`setStarting` recording it. Deletion renames the release into
`<state_dir>/trash/` before removing it, so an interrupted delete leaves the
release whole and the next sweep finishes it.

Before a build starts it must see at least `gc.min_free` free on the state
filesystem; below that the sweep runs once and, if space is still short, the
build fails with `insufficient disk`, recorded on the deployment like any other
build failure. A full disk is then a legible failure at the start of a build
rather than a compiler dying with `no space left on device` partway through one.

## Recovery

On `serve` start, before the daemon accepts traffic, recovery walks every
record:

- **`stopped` and `failed` are terminal: never revived.** A deliberate stop, or
  a failure the operator has seen, is not undone by a restart. A failed
  deployment's release is left running if it is.
- **`live`: if the application unit is active, leave it alone; if it is not,
  start it** from the record (project and ref from the record, build and run from
  the record). "Actually active" is a real `systemctl --user is-active` check
  behind the `internal/units` seam. **A temporary deployment is the exception:**
  if it is `live` and its application unit is not active, it is recorded
  `stopped` rather than started, because a preview must not outlive a reboot.
  This is also what brings a non-temporary deployment back after a reboot,
  through the same `up` path a create uses.
- **`building` and `starting` describe an operation that died with the previous
  process.** If a release is somehow still active under one (the daemon died
  mid-swap), converge it to the ref rather than guess which commit is running;
  otherwise mark it stopped and stop its leftover units.

A record that carries no clone URL and names a project no longer in `projects.json`
cannot be re-driven and is recorded stopped, with its leftover units stopped.

Invariant 7 has two halves that apply to disjoint states: "anything not actually
active is marked stopped" is the in-flight (`building`/`starting`) case, and
"everything that should be running is started" is the `live` case. An `up` that
finds a stopped record aborts rather than reviving it, so a stop that lands
during a create, a redeploy, or a poll converge wins. Recovery logs and
continues past a single deployment's failure; one bad deployment must not stop
the daemon. The one deliberate exception is the explicit resume: `BeginResume`
claims a stopped record (`stopped → building`) atomically, and `Resume` then
converges it through the same `up`, reusing the node, port block, and URL.
Nothing automatic calls either — see [05-api.md](05-api.md).

Restart reaches for the same start. The units are created with
`systemd-run --collect`, so an application that exits leaves no unit behind and
`systemctl restart` has nothing to restart; that failure is answered by starting
from the record, exactly as the `live` case above is. See
[05-api.md](05-api.md).

## Invariants

Each of these was bought with a race in a previous implementation of this shape.
Carry them over rather than rediscovering them.

1. **Build before swap.** A failed build must never take down a working
   deployment. Build, verify the artifact, and only then stop the running one.
2. **Terminal states are authoritative.** `failed` and `stopped` are never
   overwritten by a later transition, so a concurrent stop cannot be reversed by
   an in-flight build finishing. The only way out of `stopped` is an explicit
   resume, which claims the record before any build runs.
3. **One in-flight release per deployment.** Serialize. A newer commit
   supersedes a queued older one; there is never a queue of more than one.
4. **Builds are keyed by commit and completion is an atomic marker.** A release
   directory at `<builds>/<project>/<sha>/` is usable only when `.built` exists.
   Without it, discard the partial tree and redo — an interrupted build is never
   reused. The marker is read again *under the build lock*, never carried in from
   before it: the caller's reading decides only whether a build is worth starting.
   A release that exists is never discarded, because a deployment may already be
   running from it — its application's working directory *is* that checkout, and
   it may be resolving its own source through the `.git` inside it.
5. **Re-read before every state write.** Take the record lock, re-read, mutate,
   write. A value captured elsewhere — the node's URL, for instance — must be
   merged, not clobbered by a stale copy.
6. **The log path must not hold the lifecycle lock.** If writing a log line can
   block behind a `Stop` that is itself waiting on the process's output, the
   thing deadlocks. The log path takes only the record lock.
7. **Recover on start.** Anything not actually active is marked stopped, and
   everything that should be running is started. A restart of the daemon must
   leave the system converged, not merely alive.
8. **A deployment may only bind its own block.** After readiness, every
   listening socket is checked against the block and the kernel's ephemeral
   range. A socket inside another deployment's block, or one that is neither in
   this deployment's block nor in the ephemeral range, fails the deployment
   loudly — named port, named block, named unit. An ephemeral port outside the
   block is normal and only logged. The block is the whole story for a
   deployment; a port outside it is a real conflict or a hardcoded port, and
   either must surface at start rather than as a timeout later.

## Triggers

| Trigger | Path |
|---|---|
| Poll interval | `git ls-remote` per tracked, pollable ref; `StopExpired` per expired temporary record |
| `POST /api/deployments` | Create, then build, then start — the same code path |
| `POST .../redeploy` | Force a rebuild of the current commit |
| `POST .../resume` | Claim a stopped record (`stopped → building`), then the same "make it live" path |
| Daemon start | Recover, then a full poll |

There is deliberately no webhook receiver. A tailnet host cannot receive an
inbound webhook, so polling is the only mechanism that works everywhere, and it
has the useful property that a missed notification costs nothing.

## Convergence, not progress

Two consequences worth internalizing:

- **Never write code that assumes an event happened.** Ask "what is true now"
  and act on that.
- **Polling is the fallback for everything.** If a trigger is missed, the next
  poll fixes it within `poll_interval`. Nothing may depend on a trigger firing.

## Interaction with the API

The API writes intent and dispatches it; the loop is the safety net. `POST
/api/deployments` writes a `building` record synchronously, answers `201`, then
dispatches the same "make it live" path creation uses asynchronously through the
per-name job runner; `redeploy` does the same with a forced rebuild. Neither
handler builds anything itself, so creation, redeploy, the poll, and recovery
all run one code path. The poll exists so a missed trigger costs nothing: if a
dispatch never happened, the next `poll_interval` converges the deployment
anyway.

State transitions publish to `/api/events` so the UI updates without polling
every row. Events are a notification, not the truth; see
[05-api.md](05-api.md).

## Out of scope

- A cache of taildeploy's own, or build-time optimisation beyond what the
  toolchain provides. Builds are per commit; the toolchain's shared cache is
  reusable across them because a build runs with `-trimpath` — see
  [09-decisions.md](09-decisions.md) ("A build runs with -trimpath").
- Concurrency between deployments beyond a global build limit. One build at a
  time is acceptable and prevents a push storm from saturating the box.
