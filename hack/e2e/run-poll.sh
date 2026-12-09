#!/usr/bin/env bash
# End-to-end driver for taildeploy Phase 3: the reconciler.
#
# Runs `taildeploy serve` against real systemd with only tssp replaced in
# offline mode (TAILDEPLOY_E2E_STUB=1, exactly like run-api.sh) and proves the
# Phase 3 exit criterion in docs/01-plan.md:
#
#   push a commit to a tracked ref and the deployment rebuilds and swaps
#   without the URL changing. Kill the daemon mid-build and nothing is
#   corrupted.
#
# Concretely, with poll_interval = "2s" and a deliberately slow build
# (`sh -c 'sleep 3 && node build.mjs'`) that gives a real window:
#
#   1. create a tracked `main` deployment over the API and wait for live;
#   2. push a revision to the bare fixture repo's `main` and watch the poll
#      loop rebuild it with the URL byte-identical and the new revision served;
#   3. push a commit that breaks the build and watch it reach `failed` while
#      the working release's app unit stays active and keeps serving the last
#      good revision (docs/07 invariant 1);
#   4. kill the daemon mid-build of the newest commit, assert the record is
#      left in `building`, restart, and watch recovery converge back to live at
#      the newest commit — the URL still byte-identical and the newest revision
#      served, proving a stale in-flight state is not left behind.
#
# Usage:
#   TAILDEPLOY_E2E_STUB=1 ./run-poll.sh            # offline: only tssp replaced
#   TAILDEPLOY_AUTH_KEY_FILE=... ./run-poll.sh     # real node
#
# Requirements (checked here; the daemon adds its own Linger/tssp/state checks):
#   - go, node, git, curl, stat, tssp on PATH
#   - systemd user units with Linger=yes
#   - TAILDEPLOY_AUTH_KEY_FILE -> a reusable auth key, mode 0600 (offline mode
#     creates a throwaway one because the stub never reads it)
#
# What this CANNOT verify from a single host: a *second device* on the tailnet
# opening a deployment's URL. The host that runs a node usually cannot reach
# its own URL, so the API is driven on 127.0.0.1:8080 and the application is
# fetched on 127.0.0.1:<PORT0> — the app behind the node, which is reachable
# locally. The public URL is printed for a human on another device.

set -euo pipefail

HERE="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
ROOT="$(cd "$HERE/../.." && pwd)"
STATE="$HERE/.state"
BIN="$STATE/taildeploy"
CONFIG="$STATE/taildeploy.toml"
STATEROOT="$STATE/state"

BASE="http://127.0.0.1:8080"
NAME="poll"
BRANCH="main"
MARKER="taildeploy-e2e-build-marker:v1"

UI_UNIT="taildeploy-ui-node"
APP_UNIT="taildeploy-$NAME-app"
NODE_UNIT="taildeploy-$NAME-node"
RECORD="$STATEROOT/deployments/$NAME/deployment.json"

SERVE_PID=""
SERVE_LOG="$STATE/serve.log"
STUB_KEY=""

log() { printf '\033[1m==> %s\033[0m\n' "$*"; }
die() { printf 'run-poll.sh: %s\n' "$*" >&2; exit 1; }

SUCCESS=0
on_exit() {
  # Kill the daemon: SIGTERM (graceful), then SIGKILL as a backstop, then reap.
  # Deployments are their own units, but a failed run must not leak throwaway
  # units, so stop them best-effort.
  if [[ -n "$SERVE_PID" ]]; then
    kill "$SERVE_PID" 2>/dev/null || true
    sleep 0.3
    if kill -0 "$SERVE_PID" 2>/dev/null; then
      kill -9 "$SERVE_PID" 2>/dev/null || true
    fi
    wait "$SERVE_PID" 2>/dev/null || true
  fi

  for unit in "$APP_UNIT" "$NODE_UNIT" "$UI_UNIT"; do
    systemctl --user stop "$unit" 2>/dev/null || true
  done

  [[ -n "${STUB_KEY:-}" ]] && rm -f "$STUB_KEY"

  if [[ "$SUCCESS" == 1 ]]; then
    rm -rf "$STATE"
  else
    printf 'run-poll.sh: failed; state kept under %s for inspection\n' "$STATE" >&2
  fi
}
trap on_exit EXIT

# read a JSON scalar field from a file, via node.
file_get() {
  node -e 'const fs=require("fs"); const o=JSON.parse(fs.readFileSync(process.argv[1],"utf8")); const v=o[process.argv[2]]; process.stdout.write(v==null?"":String(v));' "$1" "$2"
}

# deployment_get fetches one record to $STATE/last.json; dfield reads a field
# back out of it. A missing deployment (curl -f) is a non-zero return.
deployment_get() {
  curl -fsS --max-time 5 "$BASE/api/deployments/$1" -o "$STATE/last.json"
}
dfield() { file_get "$STATE/last.json" "$1"; }

# port0_of reads the first (stable) port of a deployment from ports.json.
port0_of() {
  node -e 'const fs=require("fs"); const o=JSON.parse(fs.readFileSync(process.argv[1],"utf8")); const b=o[process.argv[2]]; process.stdout.write(b==null?"":String(b[0]));' "$STATEROOT/ports.json" "$1"
}

# poll_ready waits for the daemon's own HTTP listener to answer /api/health. If
# the process dies first, surface its log tail instead of timing out dumbly.
# Recovery runs synchronously before the listener starts, so this also waits
# out a recovery rebuild.
poll_ready() {
  local tries=0
  while true; do
    if ! kill -0 "$SERVE_PID" 2>/dev/null; then
      die "serve exited early; $(basename "$SERVE_LOG") tail: $(tail -n 20 "$SERVE_LOG" 2>/dev/null | tr '\n' ' ')"
    fi
    if curl -fsS --max-time 2 "$BASE/api/health" >/dev/null 2>&1; then
      return 0
    fi
    tries=$((tries + 1))
    ((tries > 120)) && die "daemon did not become healthy on $BASE within ~60s"
    sleep 0.5
  done
}

# wait_state polls GET /api/deployments/<name> until state == want. It is the
# only synchronisation used for state: no fixed sleeps.
wait_state() {
  local name="$1" want="$2" timeout="${3:-120}" start=$SECONDS state=""
  while true; do
    if state="$(dfield_state "$name")"; then
      [[ "$state" == "$want" ]] && return 0
    fi
    ((SECONDS - start > timeout)) &&
      die "deployment $name did not reach state $want within ${timeout}s (last: ${state:-unreachable})"
    sleep 0.2
  done
}

# dfield_state fetches the record and prints its state, or returns non-zero if
# the request failed.
dfield_state() {
  deployment_get "$1" 2>/dev/null || return 1
  dfield state
}

# wait_live_at waits until the deployment is live at exactly want_commit. A
# failure at the wanted commit is fatal at once and reports the record's error,
# rather than waiting out the timeout.
wait_live_at() {
  local name="$1" want="$2" timeout="${3:-120}" start=$SECONDS state="" commit=""
  while true; do
    if state="$(dfield_state "$name")" && commit="$(dfield commit)"; then
      [[ "$state" == live && "$commit" == "$want" ]] && return 0
      [[ "$state" == failed && "$commit" == "$want" ]] &&
        die "deployment $name failed at $want: $(dfield error)"
    fi
    ((SECONDS - start > timeout)) &&
      die "deployment $name did not reach live at $want within ${timeout}s (last: state=${state:-?} commit=${commit:-?})"
    sleep 0.2
  done
}

# wait_building_inflight waits until the record on disk is `building` and a
# build of <project>@<commit> has actually started and has not completed: the
# build log exists and the .built marker (written only on success, docs/07
# invariant 4) is absent. That is the precise window the kill below needs.
wait_building_inflight() {
  local project="$1" commit="$2" timeout="${3:-30}" start=$SECONDS
  local root="$STATEROOT/builds/$project/$commit"
  while true; do
    if [[ "$(file_get "$RECORD" state)" == building && -f "$root/build.log" && ! -f "$root/.built" ]]; then
      return 0
    fi
    ((SECONDS - start > timeout)) &&
      die "record never reached building with $project@$commit in flight within ${timeout}s"
    sleep 0.1
  done
}

# assert_serves fetches PORT0 and asserts every marker is in the served page.
assert_serves() {
  local port="$1"
  shift
  local body marker
  body="$(curl -fsS --max-time 15 "http://127.0.0.1:$port/")" ||
    die "local fetch of the application on PORT0=$port failed"
  for marker in "$@"; do
    grep -qF "$marker" <<<"$body" ||
      die "served page on PORT0=$port is missing marker: $marker"
  done
}

# commit_push commits the clone's working tree and pushes it to the bare repo's
# tracked branch, echoing the new commit. Synthetic identity is configured by
# the caller (nothing depends on this machine's git config).
commit_push() {
  git -C "$CLONE" add -A
  git -C "$CLONE" commit --quiet -m "$1"
  git -C "$CLONE" push --quiet origin "$BRANCH"
  git -C "$CLONE" rev-parse HEAD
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
# 127.0.0.1:8080, exactly the $BASE this script drives. poll_interval is a
# top-level TOML key, so it is injected right after auth_key_file and before
# the first [table] (the template is never modified).
log "writing resolved config (poll_interval=2s)"
sed -e "s|@STATE_DIR@|$STATEROOT|g" \
  -e "s|@AUTH_KEY_FILE@|$TAILDEPLOY_AUTH_KEY_FILE|g" \
  "$HERE/taildeploy.toml" |
  awk '{ print } /^auth_key_file[[:space:]]*=/ { print "poll_interval = \"2s\"" }' > "$CONFIG"

# The repository list is daemon data, not config: write the fixture repo's
# entry to <state_dir>/projects.json.
bash "$HERE/write-projects.sh" "$STATEROOT" "file://$REPO_GIT"
grep -q '^poll_interval = "2s"$' "$CONFIG" ||
  die "failed to inject poll_interval into the resolved config"
# The injected key must precede the first table, or TOML would bind it there.
awk '/^\[/ { exit } /^poll_interval/ { found = 1 } END { exit(found ? 0 : 1) }' "$CONFIG" ||
  die "poll_interval is not a top-level key in the resolved config"

# -- serve ------------------------------------------------------------------
log "taildeploy serve (API on $BASE)"
"$BIN" -config "$CONFIG" serve >"$SERVE_LOG" 2>&1 &
SERVE_PID=$!
poll_ready

# -- create one tracked deployment -------------------------------------------
# `main` is tracked by creation, and the build command is slow enough to
# observe mid-build. run.command comes from the repo's configured fallback.
log "POST /api/deployments (fixture/main, slow build) — waiting for live"
CREATE_STATUS="$(curl -sS -o "$STATE/create.json" -w '%{http_code}' \
  -X POST -H 'Content-Type: application/json' \
  -d '{"project":"fixture","branch":"main","name":"poll","build":{"command":["sh","-c","sleep 3 && node build.mjs"]}}' \
  "$BASE/api/deployments")"
[[ "$CREATE_STATUS" == 201 ]] || die "POST /api/deployments returned $CREATE_STATUS, want 201"
grep -q '"state":"building"' "$STATE/create.json" ||
  die "201 response did not carry \"state\":\"building\""
wait_state "$NAME" live 120
deployment_get "$NAME"

URL="$(dfield url)"
C1="$(dfield commit)"
[[ -n "$URL" && "$URL" == https://* ]] ||
  die "live URL is not a https:// URL read from the node: '$URL'"
[[ -n "$C1" ]] || die "live record has an empty commit"
PORT0="$(port0_of "$NAME")"
[[ -n "$PORT0" ]] || die "could not read PORT0 for $NAME from $STATEROOT/ports.json"
log "live: URL=$URL commit=${C1:0:7} PORT0=$PORT0"
assert_serves "$PORT0" "$MARKER"

# -- a working clone of the bare fixture -------------------------------------
CLONE="$STATE/poll-clone"
git clone --quiet "file://$REPO_GIT" "$CLONE"
git -C "$CLONE" checkout --quiet "$BRANCH"
git -C "$CLONE" config user.name "taildeploy e2e"
git -C "$CLONE" config user.email "taildeploy-e2e@example.invalid"

# -- 1. the poll moves a tracked ref; the URL does not change ----------------
log "pushing revision 1 to $BRANCH; the poll must rebuild without changing the URL"
printf '  <p id="rev">1</p>\n' >> "$CLONE/src/index.html"
C2="$(commit_push "fixture: rev1")"
[[ "$C2" != "$C1" ]] || die "rev1 commit did not advance the branch"

wait_live_at "$NAME" "$C2" 60
deployment_get "$NAME"
[[ "$(dfield url)" == "$URL" ]] ||
  die "URL changed on poll converge: '$URL' -> '$(dfield url)'"
assert_serves "$PORT0" "$MARKER" '<p id="rev">1</p>'
log "poll converged to ${C2:0:7}, URL byte-identical, PORT0 serves rev1"

# -- 2. a failed build never takes down the working release ------------------
log "pushing a build-breaking commit; want state failed, app still serving rev1"
printf 'process.exit(1);\n' > "$CLONE/build.mjs"
C3="$(commit_push "fixture: break the build")"
[[ "$C3" != "$C2" ]] || die "breaking commit did not advance the branch"

wait_state "$NAME" failed 60
deployment_get "$NAME"
[[ "$(dfield commit)" == "$C3" ]] ||
  die "failed record commit is $(dfield commit), want the failing $C3"
[[ "$(systemctl --user is-active "$APP_UNIT" 2>/dev/null || true)" == active ]] ||
  die "app unit $APP_UNIT is not active after a failed build (docs/07 invariant 1)"
assert_serves "$PORT0" "$MARKER" '<p id="rev">1</p>'
log "failed build left the release up: $APP_UNIT active, PORT0 still serves rev1"

# -- 3. kill the daemon mid-build; recovery must converge, not strand ---------
# The build is deliberately slow, so there is a real window. The poll loop's
# converge swaps via `starting`, not `building`, so forcing a rebuild of the
# same newest commit through the API's redeploy is what puts the record in
# `building`. A poll tick that already picked the commit up refuses the redeploy
# with a 409 while it converges; wait for it to settle, then redeploy again.
log "pushing a fixed revision 2, then forcing a slow rebuild of it"
git -C "$CLONE" show "$C2:build.mjs" > "$CLONE/build.mjs"
printf '  <p id="rev">2</p>\n' >> "$CLONE/src/index.html"
C4="$(commit_push "fixture: rev2 (fixed build)")"
[[ "$C4" != "$C3" ]] || die "fixing commit did not advance the branch"

redeploy() {
  curl -sS -o "$STATE/redeploy.json" -w '%{http_code}' \
    -X POST "$BASE/api/deployments/$NAME/redeploy"
}
REDEPLOY_STATUS="$(redeploy)"
if [[ "$REDEPLOY_STATUS" == 409 ]]; then
  # A poll converge was mid-flight (starting). Let it settle, then force the
  # slow rebuild so the record is `building` with a build in flight.
  log "redeploy refused (409); a poll converge is in flight, waiting for it to settle"
  wait_live_at "$NAME" "$C4" 120
  REDEPLOY_STATUS="$(redeploy)"
fi
[[ "$REDEPLOY_STATUS" == 200 ]] ||
  die "redeploy returned $REDEPLOY_STATUS, want 200"
grep -q '"state":"building"' "$STATE/redeploy.json" ||
  die "redeploy did not answer with \"state\":\"building\""

wait_building_inflight "fixture" "$C4" 30
[[ "$(file_get "$RECORD" state)" == building ]] ||
  die "record left building before the kill; got $(file_get "$RECORD" state)"
log "SIGKILL serve mid-build of ${C4:0:7}"
kill -9 "$SERVE_PID" 2>/dev/null || true
wait "$SERVE_PID" 2>/dev/null || true
SERVE_PID=""

[[ "$(file_get "$RECORD" state)" == building ]] ||
  die "record was left in $(file_get "$RECORD" state), want building after SIGKILL"
log "record survives the kill in building"

# -- 4. restart: recovery converges rather than stranding the record ---------
SERVE_LOG="$STATE/serve2.log"
log "restarting serve; recovery must converge to ${C4:0:7}"
"$BIN" -config "$CONFIG" serve >"$SERVE_LOG" 2>&1 &
SERVE_PID=$!
poll_ready
wait_live_at "$NAME" "$C4" 120
deployment_get "$NAME"
[[ "$(dfield url)" == "$URL" ]] ||
  die "URL changed across recovery: '$URL' -> '$(dfield url)'"
assert_serves "$PORT0" "$MARKER" '<p id="rev">2</p>'
log "recovery converged to ${C4:0:7}: URL still byte-identical, PORT0 serves rev2"

# -- what genuinely needs another device -------------------------------------
printf '\npublic URL: %s\n' "$URL"
printf 'the host running the node usually cannot reach its own URL; open it\n'
printf 'from another device on the tailnet to verify end to end.\n\n'

SUCCESS=1
log "PASS (local scope): poll swap kept the URL, failed build kept the release, kill+restart converged."
