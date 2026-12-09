# Spikes

Measured results. Every number in these docs comes from here. Do not replace a
measured number with an estimate; re-measure and update this file.

The harness that produced all of this was ~200 lines of shell, no taildeploy
code involved. It has been restored and generalised into
[`hack/spike/`](../hack/spike/) — run it before trusting a runtime assumption
that has changed underneath you.

## 1. An application runs with no tailnet code in it

**Question.** Can the application run as a plain local process, given its public
URL as a flag, with no `tsnet` involvement at all?

**Result.** Yes. Verified two ways:

- **In the source:** the block that creates the tsnet server and blocks on
  `ListenTLS` is guarded by a flag check that is skipped when it is off, and the
  URL flag only feeds an internal `userFacingURL` field. No other tsnet path
  exists on that route.
- **At runtime:** the process log contained no node registration, the tsnet
  configuration directory stayed empty, and `ss -tnp` showed only loopback
  connections. Its own log line echoed the URL flag verbatim, proving it was
  passed through rather than derived from a node.

**Numbers.**

| | |
|---|---|
| Ready, no node (fresh data dir) | **1.18 s** |
| Ready, no node (warm data dir) | 0.90 s |
| Ready, with its own node | ~10 s |

This is the basis for the architecture: the application is a local port, and the
node is a separate process.

## 2. A node fronts a plain local port, and the URL is stable

**Question.** Does `tssp` come up in front of an arbitrary local port under
systemd, and does re-pointing it at a different backend keep the same URL?

**Result.** Yes, both.

| | |
|---|---|
| Unit start to `ready:` line, cold | **4.52 s** |
| Unit start to `ready:` line, warm, same state dir | ~2.0 s |
| Same URL after re-pointing at a different backend | **yes, identical** |
| Transport | real `https://`, no plain-HTTP fallback, so MagicDNS and HTTPS certificates are both enabled on the tailnet |

Reusing the same hostname and the same state directory keeps the node identity
and therefore the URL. This is the property the whole design rests on.

**Also observed.** Starting with only flags works under systemd, because stdin
is not a pipe there. Anything that pipes into `tssp` would take its other
contract instead — which is why the unit must always use flags.

## 3. systemd supplies the supervisor

**Question.** How much of a process supervisor do we actually have to write?

**Result.** None of it.

| Claim | Evidence |
|---|---|
| Cgroup limits are enforced, not merely accepted | `memory.max = 67108864`, `pids.max = 8`, `cpu.max = 10000 100000` read from the kernel for a unit started with `MemoryMax=64M`, `TasksMax=8`, `CPUQuota=10%` |
| Restart on failure works on a transient unit | A unit that exits 1 with `Restart=on-failure,RestartSec=1` logged **4 attempts in 4 seconds** |
| Units outlive the process that started them | Both prototype units sat at `app.slice/…`, not in the starting process's scope |
| Boot persistence is available | `Linger=yes` on the service user, and persistent user units already present |

`Linger=yes` is a prerequisite the daemon must verify, not assume.

## 4. One node per deployment is affordable

**Question.** Is one process per node acceptable, or is many-nodes-in-one-process
needed?

**Result.** Acceptable, and the alternative would not help.

| Measurement | Value |
|---|---|
| One tsnet node process, systemd `MemoryCurrent` | **30.9 MB** |
| Same process, RSS | 50.7 MB |
| Same process, threads | 14 |
| A plain application process, for scale | 1.9 MB |
| Peers visible to the host (netmap size) | 110 |

Twenty deployments is therefore roughly 600 MB–1 GB of nodes on a box with 27 GB
free. The real ceiling is per-node — every node is a peer in every *device's*
netmap — so packing nodes into one process would not move it.

**Also verified.** Multiple nodes each serving `:443` do not collide, because a
tsnet node's `:443` lives in its own userspace network stack rather than the
host's. The host's listener list contains no `:443` entry for a node that is
actively serving on 443.

## 5. Node naming holds up against a real repository

**Question.** Does the naming scheme produce unique, label-safe, stable names
for real branch names?

**Result.** Yes, on a corpus of **4893** branch names from a production
repository, including the longest at 94 characters, seven-level-deep names,
mixed case, dots and underscores.

| | |
|---|---|
| Refs | 4893 |
| Distinct node names | 4893 |
| **Collisions** | **0** |
| Truncated, short project prefix | 91 |
| Truncated, long project prefix | 317 |
| Longest resulting name | exactly 63 |

Remaining theoretical collision source: two distinct git refs that reduce to the
same label (`feature/foo` against `feature-foo`, or `Foo` against `foo`). Zero
instances in the corpus, so it is a guard to add rather than a blocker.

## 6. Build cost dominates the loop

| | |
|---|---|
| Cold build of the application | 277 s |
| Warm build, same commit, 12 GB Go build cache | 160 s |
| Deploy mechanics, total (node + application + probe) | **~3.2 s** |

So a rebuild is ~98% build. Building once per commit is the accepted answer and
further optimisation is explicitly out of scope; see
[09-decisions.md](09-decisions.md).

## 7. The port block

**Result.** The application bound **9 ports spread across a 22-wide range**,
using fixed offsets from the block base. Two of them — the two shard API ports —
bound the **wildcard address `0.0.0.0`**, not loopback. Everything else was
loopback.

Consequences: allocate a range rather than a count, and be aware that an
application which binds wildcard puts those ports on the host's network. On a
shared box that is the concrete reason to want a container or network
namespace tier later — for the plumbing, not the application.

## 8. Language and runtime weight

Same task in both languages: a bare HTTP server returning `ok`.

| | Artifact | Idle HTTP server | External deps |
|---|---|---|---|
| Go | **6.7 MB**, one file, no runtime | **1.8 MB** (cgroup memory) | **0** |
| Node | needs a **932 MB** runtime on the box | 15.9 MB (cgroup memory) | package tree |

Both served 200. Supporting the language decision in
[09-decisions.md](09-decisions.md).

## 9. Environment inventory

Measured on the reference box, because availability shapes the design:

- **Present:** `systemd --user` with `Linger=yes`, `tssp` v0.4.0, `git`, Go 1.27,
  Node 24, `python3`, `busybox`.
- **Absent:** `podman`, `docker`, `buildah`, `nix`, `nixpacks`, `railpack`,
  `pack`, `mise`, `direnv`, `sccache`, and every static file server (`caddy`,
  `nginx`, `lighttpd`).

The absence of a container runtime and of any static file server is why the
design has neither a container tier nor a dependency on an external web server —
the daemon serves static releases itself.

> Superseded in part by [09-decisions.md](09-decisions.md), "v1 has one
deployment kind": v1 serves no static releases and has one deployment kind.

## 10. Access model

**Result.** The deployment tag on the reference tailnet is granted to a staff
group on ports 80 and 443, gated on device posture. A sandbox host does **not**
satisfy that posture requirement, so it cannot reach a node carrying the tag.

**Consequence for verification.** Reachability can only be confirmed from a
managed device. It cannot be confirmed from the host running the node, and it
cannot be confirmed in CI. Do not build a fake for it; verify by hand and say
that you did.

**Also observed.** A reusable auth key can itself carry the tag, in which case
the node comes up tagged with no tag flag passed. When the configured tag and
the key's tag disagree, the daemon must surface that rather than stay silent —
control drops a refused tag without error.
