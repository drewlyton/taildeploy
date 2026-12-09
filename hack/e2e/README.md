# End-to-end harness

A driven, throwaway proof of the Phase 1 exit criterion: `taildeploy up <project>
[branch]` builds a real application, starts it behind a real node, and
`taildeploy down <name>` takes it away.

## What lives here

| Path | Role |
|---|---|
| `app/` | A tiny static-site fixture with a real `build` step (`node build.mjs` → `dist/`) and a real `start` step (`node server.mjs` → HTTP on `127.0.0.1:$PORT0`). No external dependencies. |
| `setup.sh` | Builds a throwaway **bare** git repo from `app/` with `main` and `feature/x` branches; prints the bare repo path. Idempotent. |
| `taildeploy.toml` | The committed config **template**, host settings only and placeholders only. `run.sh` resolves it into `.state/taildeploy.toml`. The project list is not config: it lives in `<state_dir>/projects.json`. |
| `write-projects.sh` | Writes the fixture project's `<state_dir>/projects.json` entry (name, `file://` URL, and its build/run overrides), so the harness never needs a `[[project]]` table. |
| `run.sh` | The driver: build the daemon, stand up the fixture, deploy, prove the app serves locally, tear down, prove the units are gone. |
| `run-api.sh` | The Phase 2 driver: `serve`, then the whole API contract with `curl` — async create (201), live state watching over `/api/events`, logs, restart/redeploy/stop, delete, and deployments surviving the daemon. |
| `run-poll.sh` | The Phase 3 driver: poll a tracked ref and swap without changing the URL, prove a failed build leaves the working release up, then kill the daemon mid-build and prove recovery converges. |
| `run-ttl.sh` | The temporary-deployment driver: a temporary deployment expires to `stopped` (record, URL, and port block kept), resumes back to `live` on the same URL, and a restart brings a persistent one back while a temporary one stays stopped. |

Everything under `.state/`, `.state-ttl/`, and `local/` is generated at run time
and gitignored. Real auth-key paths and the throwaway repo URL exist only in
`.state/`, never in a committed file.

## What it proves

1. `setup.sh` produces a bare repo deployable by branch (`file://<repo.git>`,
   refs `main` and `feature/x`).
2. The daemon's build step really runs `node build.mjs`: the served page
   contains the injected marker `taildeploy-e2e-build-marker:v1`.
3. Deploying `feature/x` really checks out `feature/x`: the page contains the
   branch paragraph `<p id="branch">feature/x</p>` that only that ref carries.
4. The application comes up behind a node and is reachable at
   `http://127.0.0.1:<PORT0>/` (the port the daemon allocated and recorded).
5. `taildeploy down <name>` stops the app and node units; `run.sh` fails if
   either stays active.

### What `run-poll.sh` adds (Phase 3)

`run-poll.sh` drives the reconciler over the same fixture, with
`poll_interval = "2s"` injected into the resolved config and a deliberately slow
build (`sh -c 'sleep 3 && node build.mjs'`) so a rebuild has an observable
window. It proves the Phase 3 exit criterion in
[docs/01-plan.md](../../docs/01-plan.md):

1. A created `main` deployment is live; its URL and commit are recorded.
2. Pushing a new revision to the bare repo's `main` is picked up by the poll
   loop within `poll_interval`: the deployment rebuilds, the URL is byte-for-byte
   unchanged, and `127.0.0.1:<PORT0>` serves the new revision. The URL is read
   from the node once and never recomputed.
3. Pushing a commit that breaks the build reaches `state == "failed"` while the
   app unit `taildeploy-<name>-app` stays active and keeps serving the last good
   revision — docs/07 invariant 1 (build before swap).
4. Pushing a fix, then killing the daemon (`SIGKILL`) mid-build of the newest
   commit leaves the record in `building`. On restart, recovery must converge it
   back to `live` at the newest commit, with the URL still byte-identical and
   the newest revision served, rather than stranding a stale in-flight state.

Because the poll loop's converge swaps via `starting` (not `building`), the
script forces the mid-build snapshot through the API's `redeploy`, which is what
marks a rebuild `building`; the commit being built and the on-disk record are
otherwise the same as a poll-driven rebuild.

### What `run-ttl.sh` adds (temporary deployments)

`run-ttl.sh` drives the temporary-deployment contract over the same fixture,
with `poll_interval = "2s"` so the TTL reaper runs promptly:

1. Creating `e2ettl-temp` with `{"temporary":true,"ttl_days":1}` yields a live
deployment that carries `temporary: true`, `ttl_days: 1`, a non-empty
`expires_at`, a node-read `url`, and a port block.
2. Rewriting `expires_at` in `state/deployments/e2ettl-temp/deployment.json` to
the past makes the reaper stop it: `state == "stopped"` **without deleting** it.
The stopped record keeps the same `url`, the same `ports`, and `temporary: true`
— the core acceptance that expiry stops, it does not delete.
3. `POST /api/deployments/e2ettl-temp/resume` brings it back to `live` with the
**same URL** (the node is reused) and a renewed `expires_at` in the future.
4. A `live` persistent deployment (`e2ettl-persist`, no `temporary`) is created.
SIGTERMing the daemon and stopping its four transient units simulates a reboot:
on restart, recovery brings the persistent deployment back to `live` on the same
URL with no human, while the temporary one stays `stopped` (and resumable).

**This harness must not run while another taildeploy daemon is running.** The
daemon's own UI node unit is unavoidably named `taildeploy-ui-node` (the name is
not configurable), so a second daemon would re-register the first one's UI node.
Stop any running daemon first. To coexist with a live daemon for other harnesses,
`run-ttl.sh` isolates itself: it listens on `127.0.0.1:18080` (override with
`TAILDEPLOY_E2E_LISTEN`), uses its own state directory `.state-ttl`, and
pre-reserves ports 20000–29999 in its `ports.json` so its allocations start at
30000 and cannot collide with a daemon allocating from 20000.

## How to run it

```sh
# Preconditions:
#   - systemd user sessions with Linger=yes (loginctl enable-linger)
#   - tssp on PATH
#   - Go, Node (24), git, curl
#   - a reusable Tailscale auth key, mode 0600, never committed anywhere

export TAILDEPLOY_AUTH_KEY_FILE=/path/outside/the/repo/authkey
hack/e2e/run.sh                      # deploys fixture @ feature/x
hack/e2e/run.sh fixture main         # deploy the other branch
TAILDEPLOY_E2E_STUB=1 hack/e2e/run-api.sh   # Phase 2 API, offline (tssp stubbed)
TAILDEPLOY_E2E_STUB=1 hack/e2e/run-poll.sh  # Phase 3 reconciler, offline
TAILDEPLOY_E2E_STUB=1 hack/e2e/run-ttl.sh   # temporary deployments (stop the daemon first)
```

Optional overrides for tags or anything else the template does not cover: drop
a complete config at `hack/e2e/local/taildeploy.toml` (gitignored) and point it
at a source path you created with `setup.sh`. A project and its build/run live
in `<state_dir>/projects.json`, not the config; `write-projects.sh` shows the shape.

## What genuinely needs a second device

The one hop this script **cannot** verify from a single host is the final one:
another device on the tailnet opening the printed public URL. The host that runs
a node usually cannot reach its own `https://<node>.<tailnet>.ts.net`, so
`run.sh` fetches `127.0.0.1:<PORT0>` (the application behind the node, which is
reachable locally) to prove the app is up, prints the public URL, and stops
there. A human on a second tailnet device must open that URL to confirm the node
forwards to the app. No `--no-tailnet` mode is provided because there is no
honest local substitute for that last check.
