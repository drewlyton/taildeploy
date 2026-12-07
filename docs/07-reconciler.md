# Reconciler

"Keep it up to date" is one loop. Model it as desired state versus actual state,
driven by a reconciliation loop — **not** as an event pipeline.

The difference matters. An event pipeline is only correct if every event
arrives; a reconciler converges from whatever state it finds. Webhooks get
dropped, the daemon gets killed mid-build, a machine reboots. A reconciler
survives all of that by construction.

## The loop

```
every poll_interval, for each tracked deployment:
    remote = git ls-remote <url> <ref>            # the desired commit
    if remote == deployment.commit: continue      # converged
    release = build(remote)                       # may fail
    if build failed: mark failed; leave the running release alone; continue
    stop the application unit
    start the application unit on the SAME ports
    probe readiness
    if ready: persist commit, mark live
    else:     mark failed
```

The node is not touched anywhere in this loop. See
[02-architecture.md](02-architecture.md).

## Invariants

Each of these was bought with a race in a previous implementation of this shape.
Carry them over rather than rediscovering them.

1. **Build before swap.** A failed build must never take down a working
   deployment. Build, verify the artifact, and only then stop the running one.
2. **Terminal states are authoritative.** `failed` and `stopped` are never
   overwritten by a later transition, so a concurrent stop cannot be reversed by
   an in-flight build finishing.
3. **One in-flight release per deployment.** Serialize. A newer commit
   supersedes a queued older one; there is never a queue of more than one.
4. **Builds are keyed by commit and completion is an atomic marker.** A release
   directory at `<builds>/<repo>/<sha>/` is usable only when `.built` exists.
   Without it, discard the partial tree and redo — an interrupted build is never
   reused.
5. **Re-read before every state write.** Take the record lock, re-read, mutate,
   write. A value captured elsewhere — the node's URL, for instance — must be
   merged, not clobbered by a stale copy.
6. **The log path must not hold the lifecycle lock.** If writing a log line can
   block behind a `Stop` that is itself waiting on the process's output, the
   thing deadlocks. The log path takes only the record lock.
7. **Recover on start.** Anything not actually active is marked stopped, and
   everything that should be running is started. A restart of the daemon must
   leave the system converged, not merely alive.

## Triggers

| Trigger | Path |
|---|---|
| Poll interval | `git ls-remote` per tracked ref |
| `POST /api/deployments` | Create, then build, then start — the same code path |
| `POST .../redeploy` | Force a rebuild of the current commit |
| Daemon start | Recover, then a full reconcile |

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

The API writes intent; the reconciler acts on it. `POST /api/deployments` does
not build anything itself — it writes a record and wakes the loop. That keeps
one code path for "make this deployment live", used by creation, redeploy, and
recovery alike.

State transitions publish to `/api/events` so the UI updates without polling
every row. Events are a notification, not the truth; see
[05-api.md](05-api.md).

## Out of scope

- Build caching or build-time optimisation. Builds are per commit and that is
  enough.
- Concurrency between deployments beyond a global build limit. One build at a
  time is acceptable and prevents a push storm from saturating the box.
