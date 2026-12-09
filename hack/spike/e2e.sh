#!/usr/bin/env bash
# The whole runtime chain, with no tailsite code involved.
#
#     tssp node  ->  a local port  ->  an application that already knows its
#                                      public URL
#
# This is the executable specification for the unit templates in
# internal/units. When a unit template changes, change this too, or the two
# drift and this stops being evidence.
#
# It also demonstrates the startup order, which is the part of the design that
# is easiest to get wrong: the node comes up first, its URL is read back, and
# only then is the application started with that URL.
#
# Usage:
#   e2e.sh up [-- <command> [args...]]     default: a static file server
#   e2e.sh down
#   e2e.sh status
#
# Environment:
#   TAILSITE_AUTH_KEY_FILE   required for `up`; a reusable auth key, mode 0600
#   TAILSITE_TAG             optional ACL tag to request, e.g. tag:preview
#   TAILSITE_PUBLIC_URL      use this instead of the URL the node reports
#   TAILSITE_BASE            port base (default 32100)
#   TAILSITE_PORTS           how many consecutive ports (default 1)

set -euo pipefail

HERE="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
BASE="${TAILSITE_BASE:-32100}"
NODE_UNIT="tailsite-spike-node"
APP_UNIT="tailsite-spike-app"
HOSTNAME_OVERRIDE="tailsite-spike"
SITE_DIR="/tmp/tailsite-spike/site"

up() {
  local cmd=("$@")
  if [[ ${#cmd[@]} -eq 0 ]]; then
    mkdir -p "$SITE_DIR"
    printf '<!doctype html><h1>tailsite spike backend</h1>\n' >"$SITE_DIR/index.html"
    cmd=(/bin/sh -c 'exec python3 -m http.server "$PORT0" --bind 127.0.0.1')
  fi

  # 1. The node first. It binds its listeners regardless of whether anything is
  #    behind it yet, so it can come up before the application exists — which is
  #    required, because the application needs the URL the node reports.
  echo "-> node"
  local ready_line url
  ready_line="$("$HERE/run-node.sh" "$BASE" "$NODE_UNIT" "$HOSTNAME_OVERRIDE")"
  url="${TAILSITE_PUBLIC_URL:-$(printf '%s\n' "$ready_line" | sed -n 's/^ready: //p')}"
  printf '%s\n' "$ready_line" | sed 's/^/   /'
  if [[ -z "$url" ]]; then
    echo "e2e.sh: the node did not report a URL" >&2
    return 1
  fi

  # 2. Then the application, told the URL it is reachable at.
  echo "-> application"
  cd "${TAILSITE_APP_DIR:-$HERE}"
  local out
  out="$(TAILSITE_APP_UNIT="$APP_UNIT" TAILSITE_PUBLIC_URL="$url" "$HERE/run-app.sh" "$BASE" "${cmd[@]}")"
  echo "   $out"

  echo
  echo "public URL: $url"
  echo "the host running the node usually cannot reach it; open it from another"
  echo "device on the tailnet. A 502 there means the node is up and the"
  echo "application is not."
  echo
  echo "tear down with: $HERE/e2e.sh down"
}

down() {
  systemctl --user stop "$APP_UNIT" "$NODE_UNIT" 2>/dev/null || true
  echo "stopped $APP_UNIT and $NODE_UNIT"
  echo "note: the node is not logged out, so control holds its name until it"
  echo "reaps the offline node."
}

status() {
  for u in "$APP_UNIT" "$NODE_UNIT"; do
    printf '%-24s %-9s %s\n' "$u" \
      "$(systemctl --user show "$u" -p ActiveState --value 2>/dev/null || echo absent)" \
      "$(systemctl --user show "$u" -p ExecStart --value 2>/dev/null | grep -oE '\-\-serve [^ ]*|http\.server [^ ]*' | head -1)"
  done
  printf '%-24s %s\n' "backend local" \
    "$(curl -sS -o /dev/null -w 'http %{http_code}' --max-time 3 "http://127.0.0.1:${BASE}/" 2>/dev/null || echo unreachable)"
  journalctl --user -u "$NODE_UNIT" --no-pager -o cat 2>/dev/null | grep -m1 '^ready:' | sed "s/^/$(printf '%-24s' 'node public')/" || true
}

case "${1:-up}" in
  up)
    shift || true
    [[ "${1:-}" == "--" ]] && shift
    up "$@"
    ;;
  down) down ;;
  status) status ;;
  *)
    echo "usage: e2e.sh [up [-- cmd...] | down | status]" >&2
    exit 2
    ;;
esac
