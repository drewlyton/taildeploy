#!/usr/bin/env bash
# Start a process on an allocated port block, the way taildeploy does.
#
# Usage:  run-app.sh <port-base> <command> [args...]
#
# Exported to the process:
#   PORT0 .. PORTn-1   the block, n = TAILDEPLOY_PORTS
#   PORT               alias for PORT0
#   DATA               a directory that survives restarts
#   PUBLIC_URL         the URL the fronting node will serve
#
# Environment:
#   TAILDEPLOY_PORTS       consecutive ports to reserve (default 1)
#   TAILDEPLOY_DATA_DIR    default /tmp/taildeploy-spike/data
#   TAILDEPLOY_PUBLIC_URL  the URL the node reports (default a local placeholder)
#   TAILDEPLOY_APP_UNIT    run as this systemd unit, so the process survives
#                          whatever started this script (previews in the real
#                          tool are transient units; services are unit files)
#
# Prints `READY <seconds> http://127.0.0.1:<port-base>/` on success.

set -euo pipefail

BASE="${1:?usage: run-app.sh <port-base> <command> [args...]}"
shift
if [[ $# -eq 0 ]]; then
  echo "run-app.sh: no command given" >&2
  exit 2
fi

PORTS="${TAILDEPLOY_PORTS:-1}"
DATA="${TAILDEPLOY_DATA_DIR:-/tmp/taildeploy-spike/data}"
PUBLIC_URL="${TAILDEPLOY_PUBLIC_URL:-http://127.0.0.1:${BASE}/}"
UNIT="${TAILDEPLOY_APP_UNIT:-}"

mkdir -p "$DATA"

# PORT is an alias for PORT0, matching docs/03-runtime.md.
ENV_VARS=("PORT0=${BASE}" "PORT=${BASE}" "DATA=$DATA" "PUBLIC_URL=$PUBLIC_URL")
for ((i = 1; i < PORTS; i++)); do
  ENV_VARS+=("PORT${i}=$((BASE + i))")
done

START_NS=$(date +%s%N)

if [[ -n "$UNIT" ]]; then
  systemctl --user stop "$UNIT" 2>/dev/null || true
  systemctl --user reset-failed "$UNIT" 2>/dev/null || true
  setenv=()
  for kv in "${ENV_VARS[@]}"; do setenv+=("--setenv=${kv}"); done
  systemd-run --user --unit="$UNIT" --collect \
    --working-directory="$PWD" "${setenv[@]}" "$@" >/dev/null
else
  # shellcheck disable=SC2086
  env "${ENV_VARS[@]}" "$@" &
  APP_PID=$!
fi

for _ in $(seq 1 800); do
  code=$(curl -sS -o /dev/null -w '%{http_code}' --max-time 2 \
    "http://127.0.0.1:${BASE}/" 2>/dev/null || true)
  if [[ -n "$code" && "$code" != "000" ]]; then
    now=$(date +%s%N)
    elapsed=$(awk -v a="$START_NS" -v b="$now" 'BEGIN { printf "%.2f", (b - a) / 1e9 }')
    echo "READY ${elapsed} http://127.0.0.1:${BASE}/"
    exit 0
  fi
  if [[ -z "$UNIT" ]] && ! kill -0 "$APP_PID" 2>/dev/null; then
    echo "run-app.sh: the process exited before it was ready" >&2
    exit 1
  fi
  sleep 0.25
done

echo "run-app.sh: nothing answered on 127.0.0.1:${BASE} within 200s" >&2
exit 1
