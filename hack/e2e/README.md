# End-to-end harness

A driven, throwaway proof of the Phase 1 exit criterion: `taildeploy up <repo>
[branch]` builds a real application, starts it behind a real node, and
`taildeploy down <name>` takes it away.

## What lives here

| Path | Role |
|---|---|
| `app/` | A tiny static-site fixture with a real `build` step (`node build.mjs` → `dist/`) and a real `start` step (`node server.mjs` → HTTP on `127.0.0.1:$PORT0`). No external dependencies. |
| `setup.sh` | Builds a throwaway **bare** git repo from `app/` with `main` and `feature/x` branches; prints the bare repo path. Idempotent. |
| `taildeploy.toml` | The committed config **template**, placeholders only. `run.sh` resolves it into `.state/taildeploy.toml`. |
| `run.sh` | The driver: build the daemon, stand up the fixture, deploy, prove the app serves locally, tear down, prove the units are gone. |
| `run-api.sh` | The Phase 2 driver: `serve`, then the whole API contract with `curl` — async create (201), live state watching over `/api/events`, logs, restart/redeploy/stop, delete, and deployments surviving the daemon. |

Everything under `.state/` and `local/` is generated at run time and
gitignored. Real auth-key paths and the throwaway repo URL exist only in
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
```

Optional overrides for tags or anything else the template does not cover: drop
a complete config at `hack/e2e/local/taildeploy.toml` (gitignored) and point it
at a repo path you created with `setup.sh`.

## What genuinely needs a second device

The one hop this script **cannot** verify from a single host is the final one:
another device on the tailnet opening the printed public URL. The host that runs
a node usually cannot reach its own `https://<node>.<tailnet>.ts.net`, so
`run.sh` fetches `127.0.0.1:<PORT0>` (the application behind the node, which is
reachable locally) to prove the app is up, prints the public URL, and stops
there. A human on a second tailnet device must open that URL to confirm the node
forwards to the app. No `--no-tailnet` mode is provided because there is no
honest local substitute for that last check.
