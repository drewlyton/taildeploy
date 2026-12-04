# Open risks and how they get closed

Ordered by information gained per unit of effort. The first two need no
taildeploy code and no library, so they can run in parallel with the tssp
extraction.

## Done

**Node naming.** `internal/naming` is written and tested. Validated against 4893
real branch names from a production repository, including the longest (94
characters), seven-level-deep names, mixed case, dots, and underscores:

- 4893 refs, 4893 distinct node names, **zero collisions**
- 91 names truncated at a short repo prefix, 317 at a long one, longest result
  exactly 63 characters
- distinct long refs sharing a long prefix stay distinct via a digest suffix

The theoretical collision risk remains and is pinned by a test: distinct git
refs that slug identically (`feature/foo` and `feature-foo`, `Foo` and `foo`).
Zero instances in the corpus, so it is a guard to add, not a blocker.

## Next, no code required

### 1. Run the real workload as a plain process behind tssp

This is the highest-value test available and it validates the central
architectural bet: that `taildeploy` owns the node and the child runs as an
ordinary process with no `tsnet` in it at all.

previewd runs the child with `--serve`, which makes the child own the node. The
whole taildeploy design says it should not. Prove it:

1. Build the child from a checkout, exactly as previewd's builder does.
2. Run it **without `--serve`**, with `--url=https://<name>.<tailnet>.ts.net`
   supplied as a flag, and a real port block.
3. Front it with the existing `tssp` CLI as a stand-in for the library:

   ```sh
   tssp --serve 127.0.0.1:$PORT0 --hostname preview-test --tag tag:dev-preview
   ```

4. Load the URL from a work device. Confirm the panel renders, and that viewer
   login still works.

What this answers, all at once:

- does the child come up and stay up without `tsnet` in it
- does `--url` propagate so redirects and absolute URLs are correct
- does the panel render with `--webdev=off` and the dev-server flag off
- is the readiness signal really just a TCP accept on the main port
- does the node's URL differ from the requested name (collision suffixing)
- how long from process start to a served panel

If this works, the `taildeploy` code that replaces the manual steps is
mechanical. If it does not, the design changes now rather than after the daemon
is written.

### 2. Measure build time, cold and warm

The spike recorded 89s for the panel and 277s for the binary, about six minutes
per deploy. That is a poor loop, and it decides whether a build cache is
required for v1 rather than a nice-to-have.

Measure: cold build of a commit; warm rebuild of the same commit; warm rebuild
after a one-line change; and where the time goes between the panel build and the
Go build. If a warm rebuild is seconds, v1 needs nothing. If it is minutes, v1
needs a shared build cache and the poll interval has to be chosen with that cost
in mind.

### 3. Fix the port block size

The child's internal ports are configured by flags, so the allocator has to hand
out a block rather than a single port. The needed size depends on the shard
count, and one of the ports binds `0.0.0.0` rather than loopback. Determine the
real requirement and what the wildcard bind exposes on a shared machine.

## Next, needs the library

### 4. Many nodes in one process

Start three nodes in one process with distinct hostnames and state directories,
serve a handler on each, and confirm all three reachable URLs, plus the
process's memory and the time to bring each up. This validates the daemon shape
independently of the rest of the design, and it is the one thing that would
force the `tssp` subprocess-per-node model back onto the table.

Watch for: memory per node with a large tailnet netmap, and whether node startup
is serialized.

### 5. Stopping a deployment promptly

Deleting a deployment destroys its state directory, but the node itself is not
logged out, so the control server reaps it after it has been offline for roughly
an hour. Confirm the actual behaviour, then decide what the UI promises when a
user clicks Stop: is the URL freed immediately, or is it held for an hour and
possibly re-registered to someone else in the meantime. That answer decides
whether Stop can be a plain delete or needs an explicit de-registration.

## Later

- a process that fails to start after the previous release was stopped: what the
  user sees, and whether v1 restarts the previous release
- path routing for a fleet too large for one node per deployment, and the ACL
  consequence of one grant covering every site behind a shared node
- certificate transparency: deployment hostnames derived from repo and branch
  names are publicly enumerable
