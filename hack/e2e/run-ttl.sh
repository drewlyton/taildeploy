#!/usr/bin/env bash
# End-to-end driver for taildeploy: the temporary-deployment TTL.
#
# Runs `taildeploy serve` against real systemd with only tssp replaced in
# offline mode (TAILDEPLOY_E2E_STUB=1, exactly like run-api.sh) and proves the
# temporary-deployment contract:
#
#   - a deployment created with {"temporary":true,"ttl_days":N} carries that
#     flag, the lifetime, an expiry, and everything a normal deployment has
#     (a URL read from the node, a stable port block);
#   - when its expiry passes it is stopped automatically — the record, the URL,
#     and the port block are KEPT, not deleted (docs/07: expiry stops, it does
#     not delete);
#   - POST /api/deployments/{name}/resume brings a stopped deployment back with
#     the same URL and a renewed expiry;
#   - a non-temporary deployment comes back on its own after the daemon is
#     restarted (a reboot), while a temporary one does not — it is left stopped
#     and resumable.
#
# This script is a *second* harness and isolates itself from a daemon that may
# already be running on this host: it listens on its own port, uses its own
# state directory, and pre-reserves the live daemon's 20000-range port block so
# its own allocations start at 30000 and can never collide with it.
#
# Usage:
#   TAILDEPLOY_E2E_STUB=1 ./run-ttl.sh            # offline: only tssp replaced
#   TAILDEPLOY_AUTH_KEY_FILE=... ./run-ttl.sh     # real node
#
#   TAILDEPLOY_E2E_LISTEN=127.0.0.1:18080 ./run-ttl.sh   # port override
#
# Requirements (checked here; the daemon adds its own Linger/tssp/state checks):
#   - go, node, git, curl, stat, tssp on PATH
#   - systemd user units with Linger=yes
#   - TAILDEPLOY_AUTH_KEY_FILE -> a reusable auth key, mode 0600 (offline mode
#     creates a throwaway one because the stub never reads it)
#
# MUST NOT run while another taildeploy daemon is running. The daemon's own UI
# node unit is unavoidably named `taildeploy-ui-node` (the name is not
# configurable), so this harness would re-register the other daemon's UI node.
# Stop any running daemon first.
#
# What this CANNOT verify from a single host: a second device opening a URL.
# The API is driven on 127.0.0.1:18080 (the daemon itself); the public URLs are
# printed for a human elsewhere.

set -euo pipefail

HERE="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
ROOT="$(cd "$HERE/../.." && pwd)"
STATE="$HERE/.state-ttl"
BIN="$STATE/taildeploy"
CONFIG="$STATE/taildeploy.toml"
STATEROOT="$STATE/state"

LISTEN="${TAILDEPLOY_E2E_LISTEN:-127.0.0.1:18080}"
HTTP_PORT="${LISTEN##*:}"
BASE="http://$LISTEN"

TEMP_NAME="e2ettl-temp"
PERSIST_NAME="e2ettl-persist"
TEMP_RECORD="$STATEROOT/deployments/$TEMP_NAME/deployment.json"

UI_UNIT="taildeploy-ui-node"
UNITS=(
  "taildeploy-$TEMP_NAME-app"
  "taildeploy-$TEMP_NAME-node"
  "taildeploy-$PERSIST_NAME-app"
  "taildeploy-$PERSIST_NAME-node"
)

SERVE_PID=""
SERVE_LOG="$STATE/serve.log"
STUB_KEY=""

# TEMP_URL / TEMP_PORTS / PERSIST_URL are captured before the reboot and
# compared after, so "unchanged" is checked, not assumed.
TEMP_URL=""
TEMP_PORTS=""
PERSIST_URL=""

log() { printf '\033[1m==> %s\033[0m\n' "$*"; }
die() { printf 'run-ttl.sh: %s\n' "$*" >&2; exit 1; }

SUCCESS=0
on_exit() {
  # Kill the daemon: SIGTERM (graceful), then SIGKILL as a backstop, then reap.
  # Deployments are their own units, but stop the ones this harness made
  # best-effort, and never touch a unit it did not create.
  if [[ -n "$SERVE_PID" ]]; then
    kill "$SERVE_PID" 2>/dev/null || true
    sleep 0.3
    if kill -0 "$SERVE_PID" 2>/dev/null; then
      kill -9 "$SERVE_PID" 2>/dev/null || true
    fi
    wait "$SERVE_PID" 2>/dev/null || true
  fi

  for unit in "${UNITS[@]}" "$UI_UNIT"; do
    systemctl --user stop "$unit" 2>/dev/null || true
  done

  if [[ -n "${STUB_KEY:-}" ]]; then
    rm -f "$STUB_KEY"
  fi

  if [[ "$SUCCESS" == 1 ]]; then
    rm -rf "$STATE"
  else
    printf 'run-ttl.sh: failed; state kept under %s for inspection\n' "$STATE" >&2
  fi
}
trap on_exit EXIT

# json_get reads a JSON field from a file, via node. Scalars print as their
# string form (a bool prints "true"/"false"); arrays and objects print as
# compact JSON. A missing/null field prints nothing.
json_get() {
  node -e 'const fs=require("fs"); const o=JSON.parse(fs.readFileSync(process.argv[1],"utf8")); const v=o[process.argv[2]]; process.stdout.write(v==null?"":(typeof v==="object"?JSON.stringify(v):String(v)));' "$1" "$2"
}

# arr_first prints the first element of a JSON array field, or exits non-zero
# for a missing or empty array.
arr_first() {
  node -e 'const fs=require("fs"); const o=JSON.parse(fs.readFileSync(process.argv[1],"utf8")); const v=o[process.argv[2]]; if(!Array.isArray(v)||v.length===0) process.exit(1); process.stdout.write(String(v[0]));' "$1" "$2"
}

# deployment_get fetches one record to $STATE/last.json; dfield reads a field
# back out of it. A missing deployment (curl -f) is a non-zero return.
deployment_get() {
  curl -fsS --max-time 5 "$BASE/api/deployments/$1" -o "$STATE/last.json"
}
dfield() { json_get "$STATE/last.json" "$1"; }

# poll_ready waits for the daemon's own HTTP listener to answer /api/health. If
# the process dies first, surface its log tail instead of timing out dumbly.
# Recovery runs synchronously before the listener starts, so this also waits
# out the restart recovery below.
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

# wait_state polls GET /api/deployments/<name> until state == want. A record
# that reaches failed is fatal at once and reports its error.
wait_state() {
  local name="$1" want="$2" timeout="${3:-120}" start=$SECONDS state=""
  while true; do
    if deployment_get "$name" 2>/dev/null; then
      state="$(dfield state)"
      [[ "$state" == "$want" ]] && return 0
      if [[ "$state" == failed ]]; then
        die "deployment $name reached state failed: $(dfield error)"
      fi
    fi
    ((SECONDS - start > timeout)) &&
      die "deployment $name did not reach state $want within ${timeout}s (last: ${state:-unreachable})"
    sleep 0.3
  done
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
[[ "$LISTEN" == *:* && "$HTTP_PORT" =~ ^[0-9]+$ ]] ||
  die "TAILDEPLOY_E2E_LISTEN must be host:port (got '$LISTEN')"

# -- fresh throwaway state -------------------------------------------------
rm -rf "$STATE"
mkdir -p "$STATE/serve" "$STATEROOT"

# -- reserve the live daemon's port range ----------------------------------
# ports.json is map[string][]int. Occupying 20000..29999 under one throwaway
# key makes the allocator skip that whole range, so this harness's blocks start
# at 30000. That keeps it from ever binding a port the real daemon (which
# allocates from 20000) already holds, even if both are up at once.
log "reserving ports 20000-29999 in $STATEROOT/ports.json"
node -e 'const fs=require("fs"); const a=[]; for(let p=20000;p<=29999;p++) a.push(p); fs.writeFileSync(process.argv[1], JSON.stringify({reserved:a})+"\n", {mode:0o600});' \
  "$STATEROOT/ports.json"
[[ -s "$STATEROOT/ports.json" ]] || die "failed to pre-seed ports.json"

# -- build the daemon ------------------------------------------------------
log "building taildeploy"
(cd "$ROOT" && go build -o "$BIN" ./cmd/taildeploy)

# -- throwaway fixture repo ------------------------------------------------
log "preparing fixture repo (main + feature/x)"
REPO_GIT="$(bash "$HERE/setup.sh" "$STATE/work")"

# -- resolved config -------------------------------------------------------
# The committed template has no `listen`, so sed substitutes the state dir and
# auth key path and awk injects the three top-level keys right after
# auth_key_file — before the first [table], or TOML would bind them there.
# listen + http_port move the API off the live daemon's 8080; poll_interval=2s
# makes the TTL reaper run promptly.
log "writing resolved config (listen=$LISTEN, poll_interval=2s)"
sed -e "s|@STATE_DIR@|$STATEROOT|g" \
  -e "s|@AUTH_KEY_FILE@|$TAILDEPLOY_AUTH_KEY_FILE|g" \
  "$HERE/taildeploy.toml" |
  awk -v listen="$LISTEN" -v port="$HTTP_PORT" '
    { print }
    /^auth_key_file[[:space:]]*=/ {
      print "listen = \"" listen "\""
      print "http_port = " port
      print "poll_interval = \"2s\""
    }' > "$CONFIG"
grep -q '^poll_interval = "2s"$' "$CONFIG" ||
  die "failed to inject poll_interval into the resolved config"
# The injected keys must precede the first table, or TOML would bind them there.
awk '/^\[/ { exit } /^listen[[:space:]]*=/ { found = 1 } END { exit(found ? 0 : 1) }' "$CONFIG" ||
  die "listen is not a top-level key in the resolved config"

# The project list is daemon data, not config: write the fixture project's
# entry to <state_dir>/projects.json.
bash "$HERE/write-projects.sh" "$STATEROOT" "file://$REPO_GIT"

# -- serve -----------------------------------------------------------------
log "taildeploy serve (API on $BASE)"
"$BIN" -config "$CONFIG" serve >"$SERVE_LOG" 2>&1 &
SERVE_PID=$!
poll_ready
log "daemon healthy on $BASE"

# -- b. create a temporary deployment ----------------------------------------
log "POST /api/deployments $TEMP_NAME (temporary, ttl_days=1)"
TEMP_BODY="$(printf '{"project":"fixture","branch":"main","name":"%s","temporary":true,"ttl_days":1}' "$TEMP_NAME")"
TEMP_STATUS="$(curl -sS -o "$STATE/create-temp.json" -w '%{http_code}' \
  -X POST -H 'Content-Type: application/json' -d "$TEMP_BODY" "$BASE/api/deployments")"
[[ "$TEMP_STATUS" == 201 ]] || die "POST /api/deployments returned $TEMP_STATUS, want 201"
[[ "$(json_get "$STATE/create-temp.json" temporary)" == "true" ]] ||
  die "create response did not carry temporary:true"
[[ "$(json_get "$STATE/create-temp.json" ttl_days)" == "1" ]] ||
  die "create response did not carry ttl_days:1 (got '$(json_get "$STATE/create-temp.json" ttl_days)')"
[[ -n "$(json_get "$STATE/create-temp.json" expires_at)" ]] ||
  die "create response has an empty expires_at for a temporary deployment"

wait_state "$TEMP_NAME" live 120
deployment_get "$TEMP_NAME"
TEMP_URL="$(dfield url)"
TEMP_PORTS="$(dfield ports)"
[[ -n "$TEMP_URL" && "$TEMP_URL" == https://* ]] ||
  die "temporary deployment URL is not a https:// URL read from the node: '$TEMP_URL'"
[[ -n "$TEMP_PORTS" && "$TEMP_PORTS" != "[]" ]] ||
  die "temporary deployment has no ports array: '$TEMP_PORTS'"
[[ "$(dfield temporary)" == "true" ]] || die "live temporary record lost temporary:true"
[[ "$(dfield ttl_days)" == "1" ]] || die "live temporary record lost ttl_days:1"
[[ -n "$(dfield expires_at)" ]] || die "live temporary record has an empty expires_at"
TEMP_PORT0="$(arr_first "$STATE/last.json" ports)" ||
  die "could not read the first port of $TEMP_NAME"
(( TEMP_PORT0 >= 30000 )) ||
  die "temporary deployment allocated port $TEMP_PORT0; the 20000-29999 reservation was not honoured"
log "temporary $TEMP_NAME live: URL=$TEMP_URL ports=$TEMP_PORTS (port0 $TEMP_PORT0 >= 30000)"

# -- c. expire it without waiting a day --------------------------------------
# The store reads deployment.json from disk on every access, so moving the
# deadline into the past is enough; the 2s poll reaper then stops it. Write via
# a temp file + rename so a concurrent read never sees a torn record.
log "rewriting expires_at in $TEMP_RECORD to one hour ago"
[[ -f "$TEMP_RECORD" ]] || die "temporary record not found on disk: $TEMP_RECORD"
node -e 'const fs=require("fs"); const p=process.argv[1]; const o=JSON.parse(fs.readFileSync(p,"utf8")); o.expires_at=new Date(Date.now()-3600e3).toISOString(); const t=p+".tmp"; fs.writeFileSync(t,JSON.stringify(o,null,2)+"\n"); fs.renameSync(t,p);' "$TEMP_RECORD"
log "polling for state==stopped (the TTL reaper runs every 2s; allow ~30s)"
wait_state "$TEMP_NAME" stopped 30

# -- d. expiry stopped it; it did NOT delete it ------------------------------
deployment_get "$TEMP_NAME"
[[ "$(dfield url)" == "$TEMP_URL" ]] ||
  die "stopped record changed the URL: '$TEMP_URL' -> '$(dfield url)' (expiry must keep it)"
[[ "$(dfield ports)" == "$TEMP_PORTS" ]] ||
  die "stopped record changed the port block: '$TEMP_PORTS' -> '$(dfield ports)' (expiry must keep it)"
[[ "$(dfield temporary)" == "true" ]] ||
  die "stopped record lost temporary:true"
log "expiry stopped $TEMP_NAME but kept URL=$TEMP_URL ports=$TEMP_PORTS (not deleted)"

# -- e. resume: same URL, fresh expiry ---------------------------------------
log "POST /api/deployments/$TEMP_NAME/resume"
RESUME_STATUS="$(curl -sS -o "$STATE/resume.json" -w '%{http_code}' \
  -X POST "$BASE/api/deployments/$TEMP_NAME/resume")"
[[ "$RESUME_STATUS" == 200 ]] || die "resume returned $RESUME_STATUS, want 200"
grep -q '"state":"building"' "$STATE/resume.json" ||
  die "resume did not answer with \"state\":\"building\""
wait_state "$TEMP_NAME" live 120
deployment_get "$TEMP_NAME"
[[ "$(dfield url)" == "$TEMP_URL" ]] ||
  die "resume changed the URL: '$TEMP_URL' -> '$(dfield url)' (the node is reused)"
RESUMED_EXP="$(dfield expires_at)"
[[ -n "$RESUMED_EXP" ]] || die "resumed record has an empty expires_at"
RESUMED_EPOCH="$(date -d "$RESUMED_EXP" +%s 2>/dev/null)" ||
  die "could not parse the resumed expires_at: '$RESUMED_EXP'"
NOW_EPOCH="$(date +%s)"
(( RESUMED_EPOCH > NOW_EPOCH )) ||
  die "resumed expires_at '$RESUMED_EXP' is not in the future"
log "resume OK: URL unchanged, expires_at renewed to $RESUMED_EXP"

# -- f. create a persistent deployment --------------------------------------
log "POST /api/deployments $PERSIST_NAME (persistent)"
PERSIST_BODY="$(printf '{"project":"fixture","branch":"main","name":"%s"}' "$PERSIST_NAME")"
PERSIST_STATUS="$(curl -sS -o "$STATE/create-persist.json" -w '%{http_code}' \
  -X POST -H 'Content-Type: application/json' -d "$PERSIST_BODY" "$BASE/api/deployments")"
[[ "$PERSIST_STATUS" == 201 ]] || die "POST /api/deployments returned $PERSIST_STATUS, want 201"
[[ "$(json_get "$STATE/create-persist.json" temporary)" == "false" ]] ||
  die "persistent create response carried temporary:true"
wait_state "$PERSIST_NAME" live 120
deployment_get "$PERSIST_NAME"
PERSIST_URL="$(dfield url)"
[[ -n "$PERSIST_URL" && "$PERSIST_URL" == https://* ]] ||
  die "persistent deployment URL is not a https:// URL: '$PERSIST_URL'"
PERSIST_PORT0="$(arr_first "$STATE/last.json" ports)" ||
  die "could not read the first port of $PERSIST_NAME"
(( PERSIST_PORT0 >= 30000 )) ||
  die "persistent deployment allocated port $PERSIST_PORT0; the 20000-29999 reservation was not honoured"
log "persistent $PERSIST_NAME live: URL=$PERSIST_URL port0=$PERSIST_PORT0"

# -- g. simulate a reboot ----------------------------------------------------
# SIGTERM the daemon gracefully (it stops only its own UI node), then stop the
# four transient deployment units by hand — that is what a reboot does to
# transient systemd units. The records on disk are untouched, which is the
# whole point: recovery must decide from them.
log "SIGTERM serve; then stop the four transient deployment units (a reboot)"
kill "$SERVE_PID" 2>/dev/null || true
wait "$SERVE_PID" 2>/dev/null || true
SERVE_PID=""
for unit in "${UNITS[@]}"; do
  systemctl --user stop "$unit" 2>/dev/null || true
done

SERVE_LOG="$STATE/serve2.log"
log "restarting serve; recovery decides from the records"
"$BIN" -config "$CONFIG" serve >"$SERVE_LOG" 2>&1 &
SERVE_PID=$!
poll_ready
log "daemon healthy again on $BASE"

# -- h. persistent comes back; temporary does not ----------------------------
log "polling $PERSIST_NAME back to live after the reboot (allow ~60s)"
wait_state "$PERSIST_NAME" live 60
deployment_get "$PERSIST_NAME"
[[ "$(dfield url)" == "$PERSIST_URL" ]] ||
  die "persistent URL changed across a reboot: '$PERSIST_URL' -> '$(dfield url)'"
log "persistent $PERSIST_NAME came back live on its own, URL unchanged"

log "polling $TEMP_NAME to stopped after the reboot (allow ~60s)"
wait_state "$TEMP_NAME" stopped 60
deployment_get "$TEMP_NAME"
[[ "$(dfield url)" == "$TEMP_URL" ]] ||
  die "temporary URL changed across a reboot: '$TEMP_URL' -> '$(dfield url)'"
[[ "$(dfield ports)" == "$TEMP_PORTS" ]] ||
  die "temporary port block changed across a reboot: '$TEMP_PORTS' -> '$(dfield ports)'"
[[ "$(dfield temporary)" == "true" ]] ||
  die "temporary record lost temporary:true across a reboot"
log "temporary $TEMP_NAME stayed stopped (resumable) across the reboot, URL+ports kept"

# -- what genuinely needs another device -------------------------------------
printf '\ntemporary URL (resumable): %s\n' "$TEMP_URL"
printf 'persistent URL (came back): %s\n' "$PERSIST_URL"
printf 'the host running a node usually cannot reach its own URL; open it from\n'
printf 'another device on the tailnet to verify the final hop end to end.\n\n'

SUCCESS=1
log "PASS: temporary deployments expire to stopped and resume; persistent ones survive a reboot."
