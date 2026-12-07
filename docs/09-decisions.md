# Decisions

Settled. Changing one of these is a design change and needs an entry here
explaining what replaced what and why.

---

## Go for the daemon

**Decision.** The daemon and CLI are Go.

**Why.** The artifact is an `ExecStart=` in a systemd unit on a box an operator
provisions. Go produces one 6.7 MB file with zero external dependencies; the
TypeScript equivalent needs a 932 MB runtime installed, or an embedded runtime
that is larger and less proven for a long-lived daemon. The daemon holds an auth
key that can register nodes and shells out to `systemctl`, so a near-zero
dependency surface is a security property, not just taste.

**Cost.** Two things TypeScript would do better: the state machine and config
variants would be discriminated unions with exhaustive checks, and config
validation would come from a schema library rather than hand-rolled code. Both
are small and neither changed the outcome.

**Revisit if** the UI ever becomes the product and the daemon shrinks to a job
runner. The seam is the JSON API; moving the UI to TypeScript costs nothing on
the daemon side.

---

## React for the UI

**Decision.** A Vite + React + TypeScript single-page application, embedded in
the Go binary.

**Why.** Requested, and the management surface outgrew one page: a list with
live state, a repo-and-ref picker over thousands of refs, per-deployment logs,
and a detail view with actions. Hand-rolling that with inline JavaScript would
mean reimplementing caching, polling, and invalidation badly.

**Cost — this reverses an earlier decision.** The design previously specified
one HTML file with no build step, precisely to avoid a second toolchain. That
is now gone: the repository has Node, npm, Vite, and a build that must run
before the binary is useful.

**Mitigation.** `go build ./...` and `go test ./...` must still work with no
Node installed. This is achieved with a committed placeholder in `web/dist` and
a `//go:build !dev` / `//go:build dev` split in `internal/web`. The frontend
build is a prerequisite for shipping, never for compiling or testing.

---

## systemd is the supervisor

**Decision.** Every deployment is systemd user units. The daemon generates and
controls them and otherwise stays out of the process business.

**Why.** Measured: cgroup limits enforced in the kernel's own files, journald
for logs with rotation and tailing, `Restart=on-failure` restarting a failing
process every second, and lifetimes independent of the daemon. That is the
largest single chunk of code the design would otherwise contain, and it is the
part most likely to be subtly wrong.

**Cost.** Linux only, and `Linger=yes` becomes a prerequisite the daemon must
verify rather than assume.

**Revisit if** a non-systemd target ever matters. The `internal/units` interface
is the seam.

---

## No containers

**Decision.** Isolation is a plain process with cgroup limits. No image, no
runtime.

**Why.** No container runtime is installed and none will be. A container would
also have to bind-mount the checkout, which the process runtime already
requires, so it buys less than it appears to.

**Cost.** A repository whose build genuinely needs an image cannot be deployed.
If that becomes necessary it is a new kind, not a change to this one.

---

## One node per deployment, as a unit, not a library

**Decision.** Each deployment gets its own `tssp` process in its own systemd
unit. No many-nodes-in-one-process, no linked library.

**Why.** The library was only needed for two things: many nodes in one process,
and swapping a handler under a stable node. Both were consequences of the daemon
owning the nodes. With systemd owning the processes, one node per process is
exactly the shape `tssp`'s CLI already has, and the second need disappears
because the port block is stable.

**Cost.** One process and roughly 31–51 MB per deployment. At tens of
deployments that is nothing. The real ceiling — every node being a peer in every
device's netmap — is per-node and would not be improved by the change.

**Bonus.** The daemon has no tsnet dependency, and the reconciler is testable by
faking `systemctl` rather than by mocking a node layer.

**Revisit if** there is no systemd, or `journalctl --user` is unavailable, or
the unit count genuinely hurts. Before adopting a library, consider the smaller
change: a `--status-file` flag in `tssp` that writes the URL and applied tags as
JSON, removing the journal parse.

---

## The node is never restarted by a rebuild

**Decision.** The port block is allocated once per deployment and reused by
every release. A rebuild restarts the application only.

**Why.** This is what keeps URLs stable. If the port moved between releases, the
node would have to be re-pointed, and re-pointing means restarting it, which
re-registers the node and risks the URL.

**Cost.** Blue/green swaps need a second port block. v1 uses stop-then-start and
accepts a few seconds of 502 on a URL nobody is watching.

---

## Poll; do not build a webhook receiver

**Decision.** Tracked refs are checked with `git ls-remote` on an interval.

**Why.** A tailnet-only host cannot receive an inbound webhook at all, so
polling is the only mechanism that works everywhere. It also makes a missed
notification cost nothing, and it fits the reconciler model: converge from what
is true, do not depend on an event arriving.

---

## Three kinds, derived from config

**Decision.** `process`, `static`, and `external`, derived from which keys are
set rather than declared.

**Why.** The rule underneath is that a deployment is just a local port. Three
derived kinds express every case with no mode field to keep consistent, and an
ambiguous config is an error rather than a guess.

---

## `run.command` is an argv array, not a shell string

**Decision.** Config specifies argv. `${PORT0}`, `${DATA}`, `${PUBLIC_URL}` and
friends are expanded when the unit is generated, producing a literal `ExecStart`.

**Why.** No shell sits between systemd and the application, so signals and exit
status are correct and the process tree is one deep. `systemctl show` displays
exactly what runs.

**Cost.** A repository needing shell features must say `["/bin/sh", "-c", "..."]`
and accept the shell.

---

## Secrets live in files referenced by `EnvironmentFile=`

**Decision.** No secret value ever appears in config, in a unit file, or in
`ExecStart`. Config names a `0600` file; systemd reads it.

**Why.** Anything substituted into `ExecStart` is visible to `systemctl show`
and to every user on the box. Anything in a unit file is visible in the same
places. `EnvironmentFile=` is the one path that is not.

---

## Transient units for previews, persistent for services

**Decision.** Previews are `systemd-run` units that vanish on reboot. Services
are unit files, enabled.

**Why.** A preview that does not outlive a reboot is correct behaviour, and it
turns cleanup into a property of the system rather than a background job.

---

## The tailnet ACL is the authentication

**Decision.** No tokens, sessions, or users in the daemon. Reachability is an
ACL on the node's tag.

**Why.** It removes an entire subsystem and makes the access model the same as
everything else on the tailnet.

**Cost.** Anyone the ACL lets reach the node can use the UI, and behind a shared
node one grant covers everything behind it. The README must say this plainly
rather than implying otherwise.

---

## Never take down what works

**Decision.** A failed build leaves the running release alone. A failed start
marks the deployment failed rather than retrying into a bad state.

**Why.** The user's complaint about a deploy tool is almost never "it failed";
it is "it failed and took the working thing with it."

---

## Out of scope: build caching

**Decision.** Build once per commit. No caching, no incremental-build work, no
build-time optimisation.

**Why.** A build takes about 160s warm and 277s cold on an eight-core box, which
is the dominant cost in the loop, but optimising it is a different project with
different tradeoffs. Recorded here so it is not quietly attempted.
