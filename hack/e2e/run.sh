#!/usr/bin/env bash
# End-to-end driver for taildeploy Phase 1.
#
# Builds the daemon, prepares the throwaway fixture repo (main + feature/x),
# writes a resolved config, runs `taildeploy up <project> <ref>`, proves the
# application serves the built page on 127.0.0.1:<PORT0>, runs
# `taildeploy down <name>`, and asserts the app and node units are gone.
#
# Usage:
#   TAILDEPLOY_AUTH_KEY_FILE=... ./run.sh [project] [ref]
#
# Defaults: project=fixture, ref=feature/x (feature/x carries a distinguishable
# paragraph so deploying-by-branch is actually proven, not just assumed).
#
# Requirements (checked here; the daemon adds its own Linger/tssp/state checks):
#   - go, node, git, curl, stat, tssp on PATH
#   - systemd user units with Linger=yes
#   - TAILDEPLOY_AUTH_KEY_FILE -> a reusable auth key, mode 0600
#
# What this CANNOT verify from a single host: that a *second device* on the
# tailnet can open the printed public URL. The host that runs a node usually
# cannot reach its own URL, so the page is fetched on 127.0.0.1:<PORT0> — the
# application behind the node — and the public URL is printed for a human on
# another device. There is no honest way to check that last hop locally, so
# this script does not pretend to.

set -euo pipefail

HERE="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
ROOT="$(cd "$HERE/../.." && pwd)"
STATE="$HERE/.state"
BIN="$STATE/taildeploy"
CONFIG="$STATE/taildeploy.toml"
STATEROOT="$STATE/state"

REPO="${1:-fixture}"
REF="${2:-feature/x}"

APP_UNIT=""
NODE_UNIT=""

log() { printf '\033[1m==> %s\033[0m\n' "$*"; }
die() { printf 'run.sh: %s\n' "$*" >&2; exit 1; }

SUCCESS=0
on_exit() {
  # Never leave a throwaway unit behind, even on failure.
  [[ -n "$APP_UNIT" ]] && systemctl --user stop "$APP_UNIT" 2>/dev/null || true
  [[ -n "$NODE_UNIT" ]] && systemctl --user stop "$NODE_UNIT" 2>/dev/null || true
  [[ -n "${STUB_KEY:-}" ]] && rm -f "$STUB_KEY"
  if [[ "$SUCCESS" == 1 ]]; then
    rm -rf "$STATE"
  else
    printf 'run.sh: failed; state kept under %s for inspection\n' "$STATE" >&2
  fi
}
trap on_exit EXIT

unit_gone() {
  local unit="$1" tries=0
  while systemctl --user is-active "$unit" >/dev/null 2>&1; do
    tries=$((tries + 1))
    ((tries > 20)) && return 1
    sleep 0.5
  done
  return 0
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
  die "cmd/taildeploy does not exist yet; this harness needs the CLI"

# -- fresh throwaway state ------------------------------------------------
rm -rf "$STATE"
mkdir -p "$STATE" "$STATEROOT"

# -- build the daemon -----------------------------------------------------
log "building taildeploy"
(cd "$ROOT" && go build -o "$BIN" ./cmd/taildeploy)

# -- throwaway fixture repo ------------------------------------------------
log "preparing fixture repo (main + feature/x)"
REPO_GIT="$(bash "$HERE/setup.sh" "$STATE/work")"

# -- resolved config -------------------------------------------------------
log "writing resolved config"
sed -e "s|@STATE_DIR@|$STATEROOT|g" \
  -e "s|@AUTH_KEY_FILE@|$TAILDEPLOY_AUTH_KEY_FILE|g" \
  "$HERE/taildeploy.toml" > "$CONFIG"

# The project list is daemon data, not config: write the fixture project's
# entry to <state_dir>/projects.json.
bash "$HERE/write-projects.sh" "$STATEROOT" "file://$REPO_GIT"

# -- deploy ----------------------------------------------------------------
log "taildeploy up $REPO $REF"
UP_OUT="$("$BIN" -config "$CONFIG" up "$REPO" "$REF")"
printf '%s\n' "$UP_OUT" | sed 's/^/    /'
URL="$(printf '%s\n' "$UP_OUT" | grep -Eo 'https?://[^[:space:]]+' | tail -1)"
[[ -n "$URL" ]] || die '`taildeploy up` did not print a URL'

# The daemon allocates a stable port block and records it in ports.json. The
# key is the deployment name; the first value is PORT0 (PORT is its alias).
mapfile -t INFO < <(node --eval '
  const fs = require("fs");
  const p = JSON.parse(fs.readFileSync(process.argv[1], "utf8"));
  const k = Object.keys(p).sort()[0];
  console.log(k);
  console.log(p[k][0]);
' "$STATEROOT/ports.json")
NAME="${INFO[0]:-}"
PORT0="${INFO[1]:-}"
[[ -n "$NAME" && -n "$PORT0" ]] ||
  die "could not read deployment name and PORT0 from $STATEROOT/ports.json"
APP_UNIT="taildeploy-$NAME-app"
NODE_UNIT="taildeploy-$NAME-node"
log "deployment name: $NAME (PORT0=$PORT0, app unit $APP_UNIT)"

# -- local proof of life ----------------------------------------------------
log "fetching http://127.0.0.1:$PORT0/ (the app itself, not the node)"
BODY="$(curl -fsS --max-time 15 "http://127.0.0.1:$PORT0/")" ||
  die "local fetch of the application failed"
grep -qF "taildeploy-e2e-build-marker:v1" <<<"$BODY" ||
  die "build marker not found in the served page"
if [[ "$REF" == "feature/x" ]]; then
  grep -qF 'id="branch">feature/x</p>' <<<"$BODY" ||
    die "feature/x paragraph not found; was the wrong ref checked out?"
fi
log "local proof of life OK: the built page is served and the marker is present"

# -- what genuinely needs another device -------------------------------------
printf '\npublic URL: %s\n' "$URL"
printf 'the host running the node usually cannot reach its own URL; open it\n'
printf 'from another device on the tailnet to verify end to end.\n\n'

# -- down ---------------------------------------------------------------------
log "taildeploy down $NAME"
"$BIN" -config "$CONFIG" down "$NAME"

unit_gone "$APP_UNIT" || die "app unit $APP_UNIT is still active after down"
unit_gone "$NODE_UNIT" || die "node unit $NODE_UNIT is still active after down"
log "app and node units are gone"

SUCCESS=1
log "PASS (local scope). Tailnet reachability still needs a second device."
