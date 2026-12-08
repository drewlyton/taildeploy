#!/usr/bin/env bash
# Start a tssp node in front of a local port.
#
# The node is started as its own systemd user unit so that it outlives whatever
# started it — a background process from a shell or an agent run is killed when
# that run is reaped, and `setsid`/`nohup` do not escape that (they detach the
# session, not the cgroup).
#
# Usage:  run-node.sh <backend-port> [unit-name] [hostname]
#
# Environment:
#   TAILDEPLOY_AUTH_KEY_FILE   path to a reusable auth key (required, mode 0600)
#   TAILDEPLOY_NODE_STATE_DIR  node state directory
#                              (default /tmp/taildeploy-spike/nodes)
#   TAILDEPLOY_TAG             ACL tag to request, e.g. tag:preview (optional)
#   TAILDEPLOY_HTTPS           auto|on|off (default auto)
#   TAILDEPLOY_EPHEMERAL       true|false (default false)
#
# Prints the node's ready line and exits 0. Leaves the unit running.
#
# Reusing the same hostname and state directory keeps the same node and
# therefore the same URL across restarts. That property is load-bearing in the
# real tool; this script exists partly to demonstrate it.

set -euo pipefail

PORT="${1:?usage: run-node.sh <backend-port> [unit-name] [hostname]}"
UNIT="${2:-tssp-spike}"
HOSTNAME="${3:-taildeploy-spike}"

STATE_DIR="${TAILDEPLOY_NODE_STATE_DIR:-/tmp/taildeploy-spike/nodes}"
HTTPS="${TAILDEPLOY_HTTPS:-auto}"
# tssp defaults --ephemeral to true, so it is always passed explicitly: an
# omitted flag would silently make every node ephemeral.
EPHEMERAL="${TAILDEPLOY_EPHEMERAL:-false}"
KEY_FILE="${TAILDEPLOY_AUTH_KEY_FILE:-}"

if [[ -z "$KEY_FILE" ]]; then
  echo "run-node.sh: TAILDEPLOY_AUTH_KEY_FILE is not set" >&2
  exit 2
fi
if [[ ! -s "$KEY_FILE" ]]; then
  echo "run-node.sh: no readable auth key at $KEY_FILE" >&2
  exit 2
fi
if ! command -v tssp >/dev/null 2>&1; then
  echo "run-node.sh: tssp not found on PATH" >&2
  exit 2
fi

# The backend must answer before we advertise anything.
if ! curl -sS -o /dev/null --max-time 3 "http://127.0.0.1:${PORT}/" 2>/dev/null; then
  echo "run-node.sh: nothing answering on 127.0.0.1:${PORT} yet" >&2
  echo "             (tssp would return 502; start the backend first)" >&2
fi

mkdir -p "$STATE_DIR"

# A running unit with this name makes systemd-run fail; reset-failed alone does
# not stop it.
systemctl --user stop "$UNIT" 2>/dev/null || true
systemctl --user reset-failed "$UNIT" 2>/dev/null || true

ARGS=(
  --serve "127.0.0.1:${PORT}"
  --hostname "$HOSTNAME"
  --state-dir "$STATE_DIR"
  --authkey-file "$KEY_FILE"
  --https "$HTTPS"
  --ephemeral="$EPHEMERAL"
)
if [[ -n "${TAILDEPLOY_TAG:-}" ]]; then
  ARGS+=(--tag "$TAILDEPLOY_TAG")
fi

# Flags, not the stdin JSON contract: systemd gives the unit a stdin that is not
# a pipe, which is what selects the flags path.
systemd-run --user --unit="$UNIT" --collect \
  --setenv=TSSP_VERBOSE=1 \
  "$(command -v tssp)" "${ARGS[@]}" >/dev/null

for _ in $(seq 1 60); do
  if journalctl --user -u "$UNIT" --no-pager -o cat 2>/dev/null | grep -q '^ready:'; then
    journalctl --user -u "$UNIT" --no-pager -o cat 2>/dev/null | grep -E '^(ready|tags):' | tail -2
    exit 0
  fi
  sleep 1
done

echo "run-node.sh: unit $UNIT never reported ready:" >&2
journalctl --user -u "$UNIT" --no-pager -n 40 >&2
exit 1
