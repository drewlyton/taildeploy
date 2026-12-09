#!/usr/bin/env bash
# End-to-end driver for taildeploy Phase 2: the API contract, driven with curl.
#
# Runs `taildeploy serve`, then drives every endpoint in docs/05-api.md against
# real systemd with only tssp replaced in offline mode (TAILDEPLOY_E2E_STUB=1):
#
#   health, projects, refs, deployments (empty list), async create (201 with
#   "building" before the build finishes), watching a deployment move
#   building -> starting -> live both by polling and over /api/events, the URL
#   read from the node (never computed), local proof of life on the allocated
#   port, both log streams (build + app), restart/redeploy/stop (idempotent),
#   resuming a stopped deployment at the same URL, /api/me identity gating,
#   DELETE, and — the load-bearing Phase 2 shutdown
#   property (docs/12 @6) — proof that a deployment's app+node units keep
#   running after the daemon itself is SIGTERMed.
#
# Usage:
#   TAILDEPLOY_E2E_STUB=1 ./run-api.sh            # offline: only tssp replaced
#   TAILDEPLOY_AUTH_KEY_FILE=... ./run-api.sh     # real node
#
# Requirements (checked here; the daemon adds its own Linger/tssp/state checks):
#   - go, node, git, curl, stat, tssp on PATH
#   - systemd user units with Linger=yes
#   - TAILDEPLOY_AUTH_KEY_FILE -> a reusable auth key, mode 0600 (offline mode
#     creates a throwaway one because the stub never reads it)
#
# What this CANNOT verify from a single host: a *second device* on the tailnet
# opening the daemon's own node URL. The host that runs a node usually cannot
# reach its own URL, so the API is driven on 127.0.0.1:8080 (the daemon itself,
# not the node), the app is fetched on 127.0.0.1:<PORT0> (behind the node), and
# the UI URL captured from the daemon's stdout is printed for a human elsewhere.

set -euo pipefail

HERE="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
ROOT="$(cd "$HERE/../.." && pwd)"
STATE="$HERE/.state"
BIN="$STATE/taildeploy"
CONFIG="$STATE/taildeploy.toml"
STATEROOT="$STATE/state"

BASE="http://127.0.0.1:8080"
UI_UNIT="taildeploy-ui-node"

APP_UNITS=()
NODE_UNITS=()

SERVE_PID=""
EVENTS_PID=""
STUB_KEY=""

log() { printf '\033[1m==> %s\033[0m\n' "$*"; }
die() { printf 'run-api.sh: %s\n' "$*" >&2; exit 1; }

SUCCESS=0
on_exit() {
  # Kill the SSE capture first, then the daemon: SIGTERM (graceful), then
  # SIGKILL as a backstop, then reap. Deployments are deliberately left alone
  # here — they are their own units — but a failed run must not leak throwaway
  # units, so stop them best-effort.
  [[ -n "$EVENTS_PID" ]] && kill "$EVENTS_PID" 2>/dev/null || true
  [[ -n "$EVENTS_PID" ]] && wait "$EVENTS_PID" 2>/dev/null || true
  if [[ -n "$SERVE_PID" ]]; then
    kill "$SERVE_PID" 2>/dev/null || true
    sleep 0.3
    if kill -0 "$SERVE_PID" 2>/dev/null; then
      kill -9 "$SERVE_PID" 2>/dev/null || true
    fi
    wait "$SERVE_PID" 2>/dev/null || true
  fi

  for unit in "${NODE_UNITS[@]}" "${APP_UNITS[@]}" "$UI_UNIT"; do
    [[ -n "$unit" ]] && systemctl --user stop "$unit" 2>/dev/null || true
  done

  [[ -n "${STUB_KEY:-}" ]] && rm -f "$STUB_KEY"

  if [[ "$SUCCESS" == 1 ]]; then
    rm -rf "$STATE"
  else
    printf 'run-api.sh: failed; state kept under %s for inspection\n' "$STATE" >&2
  fi
}
trap on_exit EXIT

# read a JSON string field from a file written by an API call, via node.
json_field() {
  local file="$1" key="$2"
  node -e 'const fs=require("fs"); const o=JSON.parse(fs.readFileSync(process.argv[1],"utf8")); console.log(o[process.argv[2]] ?? "");' "$file" "$key"
}

# poll_ready waits for the daemon's own HTTP listener to answer /api/health. If
# the process dies first, surface its log tail instead of timing out dumbly.
poll_ready() {
  local tries=0
  while true; do
    if ! kill -0 "$SERVE_PID" 2>/dev/null; then
      die "serve exited early; serve.log tail: $(tail -n 20 "$STATE/serve.log" 2>/dev/null | tr '\n' ' ')"
    fi
    if curl -fsS --max-time 2 "$BASE/api/health" >/dev/null 2>&1; then
      return 0
    fi
    tries=$((tries + 1))
    ((tries > 60)) && die "daemon did not become healthy on $BASE within ~30s"
    sleep 0.5
  done
}

# poll_live polls GET /api/deployments/<name> until state==live. With
# require_intermediate=1 (default) it also asserts that at least one non-live
# state was observed first, so "moving through states" is proven, not assumed.
poll_live() {
  local name="$1" require_intermediate="${2:-1}" tries=0 state body saw=0
  while true; do
    if body="$(curl -fsS --max-time 5 "$BASE/api/deployments/$name" 2>/dev/null)"; then
      state="$(printf '%s' "$body" | sed -n 's/.*"state":"\([^"]*\)".*/\1/p')"
      case "$state" in
        live) break ;;
        failed) die "deployment $name reached state failed: $body" ;;
        building|starting) saw=1 ;;
      esac
    fi
    tries=$((tries + 1))
    ((tries > 240)) && die "deployment $name did not reach live within ~120s (last state: ${state:-unreachable})"
    sleep 0.5
  done
  if [[ "$require_intermediate" == 1 && "$saw" != 1 ]]; then
    die "deployment $name went straight to live; expected to observe building/starting first"
  fi
}

# -- offline mode ----------------------------------------------------------
# TAILDEPLOY_E2E_STUB=1 replaces tssp on PATH with a stub that prints the same
# ready: line. The whole path is exercised against real systemd; only Tailscale
# itself is replaced. A dummy auth key is created because the config requires a
# 0600 file, which the stub never reads.
if [[ "${TAILDEPLOY_E2E_STUB:-}" == 1 ]]; then
  export PATH="$HERE/stub-tssp:$PATH"
  if [[ -z "${TAILDEPLOY_AUTH_KEY_FILE:-}" ]]; then
    STUB_KEY="$(mktemp)"
    printf 'stub\n' > "$STUB_KEY"
    chmod 600 "$STUB_KEY"
    TAILDEPLOY_AUTH_KEY_FILE="$STUB_KEY"
    export TAILDEPLOY_AUTH_KEY_FILE
  fi
  printf '\033[1m==> offline mode: tssp replaced by %s/stub-tssp/tssp\033[0m\n' "$HERE"
fi

# -- prerequisites ---------------------------------------------------------
for tool in go node git curl stat tssp; do
  command -v "$tool" >/dev/null 2>&1 || die "required tool not on PATH: $tool"
done
: "${TAILDEPLOY_AUTH_KEY_FILE:?set TAILDEPLOY_AUTH_KEY_FILE to a reusable auth key, mode 0600}"
[[ -f "$TAILDEPLOY_AUTH_KEY_FILE" ]] ||
  die "auth key file not found: $TAILDEPLOY_AUTH_KEY_FILE"
[[ "$(stat -c '%a' "$TAILDEPLOY_AUTH_KEY_FILE")" == 600 ]] ||
  die "auth key file must be mode 0600: $TAILDEPLOY_AUTH_KEY_FILE"
[[ -d "$ROOT/cmd/taildeploy" ]] ||
  die "cmd/taildeploy does not exist yet; this harness needs the daemon"

# -- fresh throwaway state ------------------------------------------------
rm -rf "$STATE"
mkdir -p "$STATE/serve" "$STATEROOT"

# -- build the daemon -----------------------------------------------------
log "building taildeploy"
(cd "$ROOT" && go build -o "$BIN" ./cmd/taildeploy)

# -- throwaway fixture repo ------------------------------------------------
log "preparing fixture repo (main + feature/x)"
REPO_GIT="$(bash "$HERE/setup.sh" "$STATE/work")"

# -- resolved config -------------------------------------------------------
# The committed template has no `listen`, so the daemon serves on the default
# 127.0.0.1:8080, exactly the $BASE this script drives.
log "writing resolved config"
sed -e "s|@STATE_DIR@|$STATEROOT|g" \
  -e "s|@AUTH_KEY_FILE@|$TAILDEPLOY_AUTH_KEY_FILE|g" \
  "$HERE/taildeploy.toml" > "$CONFIG"

# The project list is daemon data, not config: write the fixture project's
# entry to <state_dir>/projects.json.
bash "$HERE/write-projects.sh" "$STATEROOT" "file://$REPO_GIT"

# -- serve ------------------------------------------------------------------
log "taildeploy serve (API on $BASE)"
"$BIN" -config "$CONFIG" serve >"$STATE/serve.log" 2>&1 &
SERVE_PID=$!

poll_ready
# The daemon prints its own node URL to stdout (a https://<ui_name>... URL,
# read from the node via internal/nodes, never computed).
UI_URL="$(grep -Eo 'https?://[^[:space:]]+' "$STATE/serve.log" | tail -1)"
[[ -n "$UI_URL" ]] || die '`serve` did not print its own node URL'
log "daemon UI URL: $UI_URL"

# -- read-only endpoints -----------------------------------------------------
log "GET /api/projects"
PROJECTS="$(curl -fsS "$BASE/api/projects")"
grep -q '"projects"' <<<"$PROJECTS" || die "GET /api/projects missing \"projects\" key"
grep -q '"fixture"' <<<"$PROJECTS" || die "GET /api/projects missing the fixture project"
log "GET /api/projects OK: $PROJECTS"

log "GET /api/projects/fixture/refs"
curl -fsS -o "$STATE/refs.json" "$BASE/api/projects/fixture/refs"
grep -q '"main"' "$STATE/refs.json" || die "refs missing main"
grep -q '"feature/x"' "$STATE/refs.json" || die "refs missing feature/x"
node -e 'const fs=require("fs"); const o=JSON.parse(fs.readFileSync(process.argv[1],"utf8")); if(!Array.isArray(o.refs)) process.exit(1);' \
  "$STATE/refs.json" || die "refs is not a JSON array (never null)"
log "GET /api/projects/fixture/refs OK (main + feature/x, a JSON array)"

log "GET /api/deployments (empty)"
curl -fsS -o "$STATE/deployments-empty.json" "$BASE/api/deployments"
node -e 'const fs=require("fs"); const o=JSON.parse(fs.readFileSync(process.argv[1],"utf8")); if(!Array.isArray(o) || o.length !== 0) process.exit(1);' \
  "$STATE/deployments-empty.json" || die "GET /api/deployments is not an empty JSON array"
log "GET /api/deployments OK: []"

# -- SSE capture (stays open across the create below) ------------------------
log "capturing /api/events in the background"
curl -sN "$BASE/api/events" >"$STATE/events.log" 2>&1 &
EVENTS_PID=$!

# -- async create -------------------------------------------------------------
log "POST /api/deployments {\"project\":\"fixture\",\"branch\":\"feature/x\"}"
CREATE_STATUS="$(curl -sS -o "$STATE/create.json" -w '%{http_code}' \
  -X POST -H 'Content-Type: application/json' \
  -d '{"project":"fixture","branch":"feature/x"}' "$BASE/api/deployments")"
[[ "$CREATE_STATUS" == 201 ]] || die "POST /api/deployments returned $CREATE_STATUS, want 201"
grep -q '"state":"building"' "$STATE/create.json" ||
  die "201 response did not carry \"state\":\"building\" (the build must not have started yet)"
NAME="$(json_field "$STATE/create.json" name)"
[[ -n "$NAME" ]] || die "create response has no name"
[[ "$NAME" == "fixture-feature-x" ]] || die "derived name is $NAME, want fixture-feature-x"
APP_UNITS+=("taildeploy-$NAME-app")
NODE_UNITS+=("taildeploy-$NAME-node")
log "created $NAME (201, state=building, before the build finished)"

# -- watch it move through its states ----------------------------------------
log "polling GET /api/deployments/$NAME until live (observing building/starting)"
poll_live "$NAME" 1
curl -fsS -o "$STATE/live.json" "$BASE/api/deployments/$NAME"

LIVE_URL="$(json_field "$STATE/live.json" url)"
[[ -n "$LIVE_URL" ]] || die "live record has an empty URL"
[[ "$LIVE_URL" == https://* ]] ||
  die "live URL does not start with https://: $LIVE_URL (it must be read from the node, never computed)"
log "live: URL read from node is $LIVE_URL"

# -- local proof of life (the app behind the node, reachable locally) ---------
PORT0="$(node -e 'const fs=require("fs"); const o=JSON.parse(fs.readFileSync(process.argv[1],"utf8")); console.log(o[process.argv[2]][0]);' "$STATEROOT/ports.json" "$NAME")"
[[ -n "$PORT0" ]] || die "could not read PORT0 for $NAME from $STATEROOT/ports.json"
log "fetching http://127.0.0.1:$PORT0/ (the app itself, not the node)"
BODY="$(curl -fsS --max-time 15 "http://127.0.0.1:$PORT0/")" ||
  die "local fetch of the application failed"
grep -qF "taildeploy-e2e-build-marker:v1" <<<"$BODY" ||
  die "build marker not found in the served page"
grep -qF 'id="branch">feature/x</p>' <<<"$BODY" ||
  die "feature/x paragraph not found; was the wrong ref checked out?"
log "local proof of life OK: built page serves on PORT0 with marker + feature/x paragraph"

# -- logs ---------------------------------------------------------------------
log "GET /api/deployments/$NAME/logs?stream=build"
BUILD_LOGS="$(curl -fsS "$BASE/api/deployments/$NAME/logs?stream=build")" ||
  die "build log request failed"
[[ -n "$BUILD_LOGS" ]] || die "build log stream is empty"
grep -qF "built" <<<"$BUILD_LOGS" || die "build log did not contain a build line"
log "build log OK (non-empty, has a build line)"

log "GET /api/deployments/$NAME/logs?stream=app&tail=50"
APP_LOGS="$(curl -fsS "$BASE/api/deployments/$NAME/logs?stream=app&tail=50")" ||
  die "app log request failed"
[[ -n "$APP_LOGS" ]] || die "app log stream is empty"
grep -qF "fixture serving" <<<"$APP_LOGS" || die "app log did not contain the fixture's listening line"
log "app log OK (non-empty, has the listening line)"

# -- events: the live broadcast proof ------------------------------------------
# The poll already saw live via /api/deployments (the truth); the SSE stream is
# the notification. Give the flushed "live" frame a moment to land, then stop it.
for _ in $(seq 1 20); do
  grep -qF '"state":"live"' "$STATE/events.log" 2>/dev/null && break
  sleep 0.25
done
kill "$EVENTS_PID" 2>/dev/null || true
wait "$EVENTS_PID" 2>/dev/null || true
EVENTS_PID=""
log "asserting /api/events carried the transitions"
grep -qF 'event: transition' "$STATE/events.log" ||
  die "events stream had no transition events"
grep -qF "\"name\":\"$NAME\",\"state\":\"building\"" "$STATE/events.log" ||
  die "events stream had no building transition for $NAME"
grep -qF "\"name\":\"$NAME\",\"state\":\"starting\"" "$STATE/events.log" ||
  die "events stream had no starting transition for $NAME"
grep -qF "\"name\":\"$NAME\",\"state\":\"live\"" "$STATE/events.log" ||
  die "events stream had no live transition for $NAME"
log "events OK: building -> starting -> live were broadcast for $NAME"

# -- mutations -----------------------------------------------------------------
log "POST /api/deployments/$NAME/restart"
RESTART_STATUS="$(curl -sS -o "$STATE/restart.json" -w '%{http_code}' \
  -X POST "$BASE/api/deployments/$NAME/restart")"
[[ "$RESTART_STATUS" == 200 ]] || die "restart returned $RESTART_STATUS, want 200"
grep -q '"state":"live"' "$STATE/restart.json" || die "restart left $NAME not live"
log "restart OK (200, still live)"

log "POST /api/deployments/$NAME/redeploy"
REDEPLOY_STATUS="$(curl -sS -o "$STATE/redeploy.json" -w '%{http_code}' \
  -X POST "$BASE/api/deployments/$NAME/redeploy")"
[[ "$REDEPLOY_STATUS" == 200 ]] || die "redeploy returned $REDEPLOY_STATUS, want 200"
grep -q '"state":"building"' "$STATE/redeploy.json" ||
  die "redeploy did not answer with \"state\":\"building\""
log "redeploy OK (200, state=building asynchronously); polling back to live"
poll_live "$NAME" 0

log "POST /api/deployments/$NAME/stop"
STOP_STATUS="$(curl -sS -o "$STATE/stop.json" -w '%{http_code}' \
  -X POST "$BASE/api/deployments/$NAME/stop")"
[[ "$STOP_STATUS" == 200 ]] || die "stop returned $STOP_STATUS, want 200"
grep -q '"state":"stopped"' "$STATE/stop.json" || die "stop did not answer with \"state\":\"stopped\""
log "stop OK (200, stopped); stopping again must also be 200"
STOP2_STATUS="$(curl -sS -o "$STATE/stop2.json" -w '%{http_code}' \
  -X POST "$BASE/api/deployments/$NAME/stop")"
[[ "$STOP2_STATUS" == 200 ]] || die "second stop returned $STOP2_STATUS, want 200 (idempotent)"
grep -q '"state":"stopped"' "$STATE/stop2.json" || die "second stop did not stay stopped"
log "second stop OK (idempotent 200)"

# -- resume: a stopped deployment comes back at the same URL ------------------
log "POST /api/deployments/$NAME/resume (the explicit revival a stop permits)"
RESUME_STATUS="$(curl -sS -o "$STATE/resume.json" -w '%{http_code}' \
  -X POST "$BASE/api/deployments/$NAME/resume")"
[[ "$RESUME_STATUS" == 200 ]] || die "resume returned $RESUME_STATUS, want 200"
grep -q '"state":"building"' "$STATE/resume.json" ||
  die "resume did not answer with \"state\":\"building\" (the claim)"
log "resume OK (200, state=building asynchronously); polling back to live"
poll_live "$NAME" 0
curl -fsS "$BASE/api/deployments/$NAME" -o "$STATE/resumed-live.json"
RESUMED_URL="$(json_field "$STATE/resumed-live.json" url)"
[[ "$RESUMED_URL" == "$LIVE_URL" ]] ||
  die "resume changed the URL: $RESUMED_URL, want the unchanged $LIVE_URL"
RESUMED_PORT0="$(node -e 'const fs=require("fs"); const o=JSON.parse(fs.readFileSync(process.argv[1],"utf8")); console.log(o[process.argv[2]][0]);' "$STATEROOT/ports.json" "$NAME")"
[[ "$RESUMED_PORT0" == "$PORT0" ]] ||
  die "resume changed the port block: $RESUMED_PORT0, want the reused $PORT0"
RESUMED_BODY="$(curl -fsS --max-time 15 "http://127.0.0.1:$PORT0/")" ||
  die "resumed deployment does not serve on $PORT0"
grep -qF "taildeploy-e2e-build-marker:v1" <<<"$RESUMED_BODY" ||
  die "resumed deployment lost its built release"
log "resume OK: same URL ($RESUMED_URL), same port block ($PORT0), app serving again"

log "GET /api/me"
ME="$(curl -fsS "$BASE/api/me")"
grep -q '"authenticated":false' <<<"$ME" ||
  die "GET /api/me did not report authenticated=false (the template config has no identity)"
log "GET /api/me OK (authenticated=false)"

# -- deployments survive the daemon (docs/12 @6) ------------------------------
log "POST /api/deployments {\"project\":\"fixture\"} (default branch, fresh live deployment)"
MAIN_STATUS="$(curl -sS -o "$STATE/create-main.json" -w '%{http_code}' \
  -X POST -H 'Content-Type: application/json' \
  -d '{"project":"fixture"}' "$BASE/api/deployments")"
[[ "$MAIN_STATUS" == 201 ]] || die "POST /api/deployments (default branch) returned $MAIN_STATUS, want 201"
MAIN_NAME="$(json_field "$STATE/create-main.json" name)"
[[ "$MAIN_NAME" == "fixture" ]] || die "derived name is $MAIN_NAME, want fixture (the repo alone on its default branch)"
poll_live "$MAIN_NAME" 0
APP_UNITS+=("taildeploy-$MAIN_NAME-app")
NODE_UNITS+=("taildeploy-$MAIN_NAME-node")
MAIN_APP_UNIT="taildeploy-$MAIN_NAME-app"
MAIN_NODE_UNIT="taildeploy-$MAIN_NAME-node"
log "deployment $MAIN_NAME live (units $MAIN_APP_UNIT / $MAIN_NODE_UNIT)"

log "SIGTERM the daemon; the deployment's app+node units must keep running"
kill "$SERVE_PID"
wait "$SERVE_PID"
SERVE_PID=""
for unit in "$MAIN_APP_UNIT" "$MAIN_NODE_UNIT"; do
  STATE_OUT="$(systemctl --user is-active "$unit" 2>/dev/null || true)"
  [[ "$STATE_OUT" == "active" ]] ||
    die "unit $unit was not active after the daemon exited (got: ${STATE_OUT:-unknown})"
done
log "app and node units still active after the daemon exited: deployments are their own units"

# -- DELETE (bring the daemon back for one last exchange) ----------------------
log "re-starting the daemon for DELETE"
"$BIN" -config "$CONFIG" serve >"$STATE/serve2.log" 2>&1 &
SERVE_PID=$!
poll_ready

log "DELETE /api/deployments/$MAIN_NAME"
DELETE_STATUS="$(curl -sS -o /dev/null -w '%{http_code}' \
  -X DELETE "$BASE/api/deployments/$MAIN_NAME")"
[[ "$DELETE_STATUS" == 204 ]] || die "DELETE returned $DELETE_STATUS, want 204"
GET_STATUS="$(curl -sS -o "$STATE/after-delete.json" -w '%{http_code}' \
  "$BASE/api/deployments/$MAIN_NAME")"
[[ "$GET_STATUS" == 404 ]] || die "GET after DELETE returned $GET_STATUS, want 404"
log "DELETE OK (204, then GET is 404)"

# -- the one hop a single host cannot check ------------------------------------
printf '\nUI node URL: %s\n' "$UI_URL"
printf 'app public URL (feature/x): %s\n' "$LIVE_URL"
printf 'the host running the daemon usually cannot reach its own node URL; open it\n'
printf 'from another device on the tailnet to verify the final hop end to end.\n\n'

SUCCESS=1
log "PASS (local scope). Tailnet reachability still needs a second device."
