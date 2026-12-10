#!/usr/bin/env bash
#
# provision.sh — bring a fresh Linux host to a running, reboot-safe taildeploy.
#
# Run this once on a machine you are dedicating to taildeploy. It installs the
# build and language toolchain through one version manager (mise), installs
# tssp, builds the daemon from this repository, installs it as a systemd *user*
# unit, and starts it. Every step is idempotent: re-run it to update.
#
# What the host ends up with
#   - build deps from apt/dnf, and mise owning go, node, pnpm, yarn, ruby
#   - tssp in /usr/local/bin
#   - /usr/local/bin/taildeploy (the built daemon, UI embedded)
#   - /etc/taildeploy/taildeploy.toml (host settings) and the auth key at 0600
#   - ~/.config/systemd/user/taildeploy.service, enabled and started
#   - Linger on the service user, and the toolchain PATH exported to the user
#     manager so the daemon and everything it builds can find node/go/ruby
#
# What it deliberately does NOT do, because only you can
#   - mint the Tailscale auth key, or grant its tag in the tailnet ACL
#   - turn on MagicDNS and HTTPS certificates for the tailnet
#   - add the git credentials a private project's clone needs
#   - create a project or a deployment; that is the UI or the CLI
#
# Usage
#   sudo hack/provision.sh --create-user --auth-key /path/to/authkey
#   hack/provision.sh --help
#
# When run from inside a checkout, --repo defaults to that checkout's origin.
# Piped, there is no checkout, so pass --repo and --ref yourself:
#
#   curl -fsSL https://raw.githubusercontent.com/<owner>/<repo>/main/hack/provision.sh \
#     | sudo bash -s -- --repo <clone-url> --create-user --auth-key /path/to/authkey
#
# The auth key is never taken on the command line as a literal: --auth-key names
# a file, and the only secret this script writes is that file's contents into
# /etc/taildeploy/authkey, mode 0600.

set -euo pipefail

[[ -n "${BASH_VERSION:-}" ]] || { echo "provision.sh: run this with bash" >&2; exit 1; }

# ---------------------------------------------------------------------------
# Defaults. Every one is overridable by a flag, and most by an environment
# variable, so this can run unattended.

REPO_URL="${TAILDEPLOY_REPO:-}"
REPO_REF="${TAILDEPLOY_REF:-main}"
INSTALL_DIR="${TAILDEPLOY_DIR:-}"
SVC_USER="${TAILDEPLOY_USER:-}"
CREATE_USER=0

STATE_DIR="${TAILDEPLOY_STATE_DIR:-/var/lib/taildeploy}"
LISTEN_ADDR="${TAILDEPLOY_LISTEN:-127.0.0.1:8080}"
UI_NAME="${TAILDEPLOY_UI_NAME:-taildeploy}"
TAG="${TAILDEPLOY_TAG:-tag:preview}"
POLL_INTERVAL="${TAILDEPLOY_POLL_INTERVAL:-30s}"

CONFIG_PATH="/etc/taildeploy/taildeploy.toml"
AUTH_KEY_DEST="/etc/taildeploy/authkey"
AUTH_KEY_SRC="${TAILDEPLOY_AUTH_KEY:-}"

MISE_TOOLS="${TAILDEPLOY_TOOLS:-go@latest node@lts pnpm@latest yarn@latest ruby@latest python@latest}"
TSSP_VERSION="${TAILDEPLOY_TSSP_VERSION:-}"

SKIP_TOOLCHAIN=0
NO_SERVICE=0
FORCE=0

# ---------------------------------------------------------------------------
# Output

if [[ -t 1 ]]; then BOLD=$'\033[1m'; YELLOW=$'\033[33m'; RESET=$'\033[0m'
else BOLD=""; YELLOW=""; RESET=""; fi

info() { printf '%s==>%s %s\n' "$BOLD" "$RESET" "$*"; }
warn() { printf '%swarning:%s %s\n' "$YELLOW" "$RESET" "$*" >&2; }
die() { printf 'provision.sh: %s\n' "$*" >&2; exit 1; }

usage() {
  cat <<'EOF'
provision.sh — take a fresh Linux host to a running, reboot-safe taildeploy.

Usage:
  hack/provision.sh [flags]

Flags:
  --user NAME           service user to run the daemon and deployments as
                        (default: $SUDO_USER, else the current user, else
                        "taildeploy" when run as root)
  --create-user         create --user if it does not exist
  --repo URL            git clone URL of taildeploy (default: the origin of
                        the checkout this script lives in)
  --ref REF             ref to build (default: main)
  --dir PATH            checkout to build in (default: <service-user-home>/taildeploy)
  --auth-key PATH       existing reusable Tailscale auth key to install at
                        /etc/taildeploy/authkey. Without it, the script stops
                        short of starting the service and prints what to run.
  --tag TAG             ACL tag applied to deployment nodes (default: tag:preview)
  --state-dir PATH      everything below lives here (default: /var/lib/taildeploy)
  --listen ADDR         API/UI listen address (default: 127.0.0.1:8080)
  --ui-name NAME        the daemon's own node name (default: taildeploy)
  --tools "LIST"        mise tools to install (default: go@latest node@lts
                        pnpm@latest yarn@latest ruby@latest python@latest)
  --tssp-version V      tssp version to install (default: latest)
  --no-toolchain        skip mise and the language toolchain
  --no-service          install nothing systemd; build and install the binary only
  --force               rewrite an existing config, reinstall tssp/mise
  -h, --help            this text

Environment: TAILDEPLOY_REPO, TAILDEPLOY_REF, TAILDEPLOY_DIR, TAILDEPLOY_USER,
TAILDEPLOY_AUTH_KEY, TAILDEPLOY_TAG, TAILDEPLOY_STATE_DIR, TAILDEPLOY_LISTEN,
TAILDEPLOY_UI_NAME, TAILDEPLOY_TOOLS, TAILDEPLOY_TSSP_VERSION.
EOF
}

# ---------------------------------------------------------------------------
# Argument parsing

while [[ $# -gt 0 ]]; do
  case "$1" in
    -h|--help)       usage; exit 0 ;;
    --user)          SVC_USER="${2:?--user needs a value}"; shift 2 ;;
    --create-user)   CREATE_USER=1; shift ;;
    --repo)          REPO_URL="${2:?--repo needs a value}"; shift 2 ;;
    --ref)           REPO_REF="${2:?--ref needs a value}"; shift 2 ;;
    --dir)           INSTALL_DIR="${2:?--dir needs a value}"; shift 2 ;;
    --auth-key)      AUTH_KEY_SRC="${2:?--auth-key needs a value}"; shift 2 ;;
    --tag)           TAG="${2:?--tag needs a value}"; shift 2 ;;
    --state-dir)     STATE_DIR="${2:?--state-dir needs a value}"; shift 2 ;;
    --listen)        LISTEN_ADDR="${2:?--listen needs a value}"; shift 2 ;;
    --ui-name)       UI_NAME="${2:?--ui-name needs a value}"; shift 2 ;;
    --tools)         MISE_TOOLS="${2:?--tools needs a value}"; shift 2 ;;
    --tssp-version)  TSSP_VERSION="${2:?--tssp-version needs a value}"; shift 2 ;;
    --no-toolchain)  SKIP_TOOLCHAIN=1; shift ;;
    --no-service)    NO_SERVICE=1; shift ;;
    --force)         FORCE=1; shift ;;
    *)               die "unknown argument: $1 (try --help)" ;;
  esac
done

# ---------------------------------------------------------------------------
# Privilege and the service user

if [[ $EUID -eq 0 ]]; then
  priv() { "$@"; }
  HAVE_ROOT=1
else
  command -v sudo >/dev/null 2>&1 || die "not root and sudo is missing; run as root or install sudo"
  priv() { sudo "$@"; }
  HAVE_ROOT=0
fi

CURRENT_USER="$(id -un)"

if [[ -z "$SVC_USER" ]]; then
  if [[ -n "${SUDO_USER:-}" && "${SUDO_USER:-}" != "root" ]]; then
    SVC_USER="$SUDO_USER"
  elif [[ "$CURRENT_USER" != "root" ]]; then
    SVC_USER="$CURRENT_USER"
  else
    SVC_USER="taildeploy"
  fi
fi

if [[ "$SVC_USER" == "root" ]]; then
  warn "running the daemon and every deployment as root is not recommended"
fi

if ! id "$SVC_USER" >/dev/null 2>&1; then
  if [[ $HAVE_ROOT -eq 1 && $CREATE_USER -eq 1 ]]; then
    info "creating service user $SVC_USER"
    priv useradd --create-home --shell /bin/bash "$SVC_USER"
  else
    die "service user '$SVC_USER' does not exist (pass --create-user, or --user NAME)"
  fi
fi

SVC_UID="$(id -u "$SVC_USER")"
SVC_GROUP="$(id -gn "$SVC_USER")"
SVC_HOME="$(getent passwd "$SVC_USER" | cut -d: -f6)"
[[ -n "$SVC_HOME" && -d "$SVC_HOME" ]] || die "cannot find the home directory of $SVC_USER"

RUNTIME_DIR="/run/user/$SVC_UID"
INSTALL_DIR="${INSTALL_DIR:-$SVC_HOME/taildeploy}"

# The PATH every user-scoped step (and, later, the daemon) runs with. It is
# written literally into environment.d so it survives a reboot, not built from
# whatever environment this script was invoked in.
USER_PATH="$SVC_HOME/.local/bin:$SVC_HOME/.local/share/mise/shims:/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin"

# Run a command as the service user, with the toolchain PATH and the runtime
# dir systemctl --user needs. This is how every user-scoped step runs, whether
# the script itself is root, a different user, or the service user.
as_user() {
  if [[ "$CURRENT_USER" == "$SVC_USER" ]]; then
    env "HOME=$SVC_HOME" "USER=$SVC_USER" "LOGNAME=$SVC_USER" \
        "XDG_RUNTIME_DIR=$RUNTIME_DIR" "PATH=$USER_PATH" "$@"
  elif [[ $EUID -eq 0 ]]; then
    if command -v runuser >/dev/null 2>&1; then
      runuser -u "$SVC_USER" -- env "HOME=$SVC_HOME" "USER=$SVC_USER" "LOGNAME=$SVC_USER" \
          "XDG_RUNTIME_DIR=$RUNTIME_DIR" "PATH=$USER_PATH" "$@"
    else
      sudo -u "$SVC_USER" -H env "XDG_RUNTIME_DIR=$RUNTIME_DIR" "PATH=$USER_PATH" "$@"
    fi
  else
    sudo -u "$SVC_USER" -H env "XDG_RUNTIME_DIR=$RUNTIME_DIR" "PATH=$USER_PATH" "$@"
  fi
}
as_user_sh() { as_user bash -c "$1"; }

# ---------------------------------------------------------------------------
# Resolve the repository

HERE="$(cd -- "$(dirname -- "${BASH_SOURCE[0]:-$PWD}")" 2>/dev/null && pwd || echo "$PWD")"
if [[ -z "$REPO_URL" && -d "$HERE/../.git" ]]; then
  REPO_URL="$(git -C "$HERE/.." config --get remote.origin.url || true)"
fi
[[ -n "$REPO_URL" ]] || die "no --repo and no git remote found; pass --repo <clone-url>"

# ---------------------------------------------------------------------------
# 1. Preconditions

info "checking preconditions"
[[ -d /run/systemd/system ]] || die "systemd is not running; this needs a systemd host (not a container without it)"
command -v systemctl >/dev/null 2>&1 || die "systemctl not found"
command -v curl >/dev/null 2>&1 || die "curl not found"
command -v git >/dev/null 2>&1 || die "git not found; install git and re-run"

if command -v apt-get >/dev/null 2>&1; then PM=apt
elif command -v dnf >/dev/null 2>&1; then PM=dnf
else die "neither apt-get nor dnf found; this script installs build deps with one of them"; fi

# ---------------------------------------------------------------------------
# 2. Build and native-extension dependencies
#
# These are what a from-source go/node/ruby/python build and a native gem each
# need. They are the same list the toolchain would fail on one by one, so they
# are installed up front instead.

APT_PACKAGES=(
  build-essential git curl ca-certificates gnupg sudo pkg-config
  libssl-dev libffi-dev libyaml-dev libreadline-dev zlib1g-dev libgdbm-dev
  libncurses-dev libgmp-dev libsqlite3-dev libbz2-dev liblzma-dev
  libxml2-dev libxslt1-dev libpq-dev
  unzip xz-utils tar
  python3 python3-venv python3-pip
  dbus-user-session
)
DNF_PACKAGES=(
  gcc gcc-c++ make git curl ca-certificates gnupg2 sudo pkgconf-pkg-config
  openssl-devel libffi-devel libyaml-devel readline-devel zlib-devel gdbm-devel
  ncurses-devel gmp-devel sqlite-devel bzip2-devel xz-devel
  libxml2-devel libxslt-devel libpq-devel
  unzip xz tar
  python3 python3-devel dbus-daemon
)

info "installing build dependencies ($PM)"
case "$PM" in
  apt)
    priv env DEBIAN_FRONTEND=noninteractive apt-get update -qq
    priv env DEBIAN_FRONTEND=noninteractive apt-get install -y --no-install-recommends "${APT_PACKAGES[@]}"
    ;;
  dnf)
    priv dnf install -y "${DNF_PACKAGES[@]}"
    ;;
esac

# ---------------------------------------------------------------------------
# 3. Linger and the systemd user manager
#
# Linger is a prerequisite the daemon refuses to run without: without it the
# user manager dies at logout and no unit comes back after a reboot. Start the
# manager now so the rest of this script can talk to it.

info "enabling linger for $SVC_USER"
priv loginctl enable-linger "$SVC_USER"

if ! priv test -d "$RUNTIME_DIR"; then
  info "starting the systemd user manager for $SVC_USER"
  priv systemctl start "user@$SVC_UID.service" || true
fi
for _ in $(seq 1 50); do
  priv test -d "$RUNTIME_DIR" && break
  sleep 0.2
done
priv test -d "$RUNTIME_DIR" ||
  die "the systemd user manager for $SVC_USER did not come up (is dbus-user-session installed?)"

# ---------------------------------------------------------------------------
# 4. tssp

if [[ $FORCE -eq 0 ]] && command -v tssp >/dev/null 2>&1; then
  info "tssp already installed: $(tssp --version 2>/dev/null || echo '?')"
else
  info "installing tssp"
  tssp_installer="$(mktemp)"
  trap 'rm -f "$tssp_installer"' EXIT
  curl -fsSL "https://github.com/drewlyton/tssp/releases/latest/download/install.sh" -o "$tssp_installer" ||
    die "could not download the tssp installer"
  if [[ -n "$TSSP_VERSION" ]]; then
    priv sh "$tssp_installer" --dir /usr/local/bin --version "$TSSP_VERSION"
  else
    priv sh "$tssp_installer" --dir /usr/local/bin
  fi
  rm -f "$tssp_installer"
  trap - EXIT
  command -v tssp >/dev/null 2>&1 || die "tssp installer finished without installing tssp"
  info "installed $(tssp --version 2>/dev/null || echo tssp)"
fi

# ---------------------------------------------------------------------------
# 5. The language toolchain, through mise
#
# mise is the version manager: it installs and shims go, node (which carries
# npm), pnpm, yarn, ruby, and python. The shims are a directory, not a shell
# hook, so a systemd unit can use them with nothing but PATH.

if [[ $SKIP_TOOLCHAIN -eq 0 ]]; then
  info "installing mise and: $MISE_TOOLS"
  as_user mkdir -p "$SVC_HOME/.local/bin"

  if [[ $FORCE -eq 1 || ! -x "$SVC_HOME/.local/bin/mise" ]]; then
    as_user bash -c 'curl -fsSL https://mise.run | MISE_INSTALL_PATH=$HOME/.local/bin/mise sh'
  fi
  [[ -x "$SVC_HOME/.local/bin/mise" ]] || die "mise did not install to $SVC_HOME/.local/bin/mise"

  read -r -a tools <<<"$MISE_TOOLS"
  as_user env MISE_YES=1 "$SVC_HOME/.local/bin/mise" use -g "${tools[@]}"
  as_user env MISE_YES=1 "$SVC_HOME/.local/bin/mise" settings set auto_install true ||
    warn "could not set mise auto_install; a project pinning an uninstalled tool version will fail its build"
  as_user env MISE_YES=1 "$SVC_HOME/.local/bin/mise" ls
else
  info "skipping the language toolchain (--no-toolchain)"
fi

# ---------------------------------------------------------------------------
# 6. Make the toolchain visible outside a login shell
#
# environment.d is what the user manager reads at startup, so it is what the
# daemon and the units it starts actually get. set-environment makes the same
# PATH live immediately, without waiting for a re-login or a reboot. Both are
# written literally because the manager starts with a minimal PATH that has no
# toolchain in it at all.

if [[ $SKIP_TOOLCHAIN -eq 0 ]]; then
  info "exporting the toolchain PATH to the user manager"
  envd="$SVC_HOME/.config/environment.d"
  as_user mkdir -p "$envd"
  envd_tmp="$(mktemp)"
  cat >"$envd_tmp" <<EOF
# Written by taildeploy hack/provision.sh. The systemd user manager reads this
# at startup, so the daemon — and every build and unit it starts — finds the
# toolchain without a login shell.
PATH=$USER_PATH
EOF
  priv install -o "$SVC_USER" -g "$SVC_GROUP" -m 0644 "$envd_tmp" "$envd/50-taildeploy.conf"
  rm -f "$envd_tmp"

  # For a human on an interactive shell.
  # shellcheck disable=SC2016  # expanded by the shell that sources the rc file, not here
  rc_block='# >>> taildeploy toolchain >>>
export PATH="'"$SVC_HOME"'/.local/bin:'"$SVC_HOME"'/.local/share/mise/shims:$PATH"
if command -v mise >/dev/null 2>&1; then eval "$(mise activate bash)"; fi
# <<< taildeploy toolchain <<<'
  for rc in "$SVC_HOME/.bashrc" "$SVC_HOME/.profile"; do
    if [[ ! -e "$rc" ]]; then as_user touch "$rc"; fi
    if ! as_user grep -q '>>> taildeploy toolchain >>>' "$rc" 2>/dev/null; then
      printf '%s\n\n' "$rc_block" | as_user tee -a "$rc" >/dev/null
    fi
  done

  as_user systemctl --user set-environment "PATH=$USER_PATH"
  manager_env="$(as_user systemctl --user show-environment 2>/dev/null || true)"
  if [[ "$manager_env" == *PATH=* ]]; then
    info "user manager PATH: $(sed -n 's/^PATH=//p' <<<"$manager_env")"
  else
    warn "could not confirm the user manager PATH; the daemon may not find the toolchain"
  fi
fi

# ---------------------------------------------------------------------------
# 7. Fetch and build the daemon

info "checking out $REPO_REF from $REPO_URL into $INSTALL_DIR"
if [[ -d "$INSTALL_DIR/.git" ]]; then
  as_user git -C "$INSTALL_DIR" fetch --prune origin
  as_user git -C "$INSTALL_DIR" checkout "$REPO_REF" 2>/dev/null ||
    as_user git -C "$INSTALL_DIR" checkout -B "$REPO_REF" "origin/$REPO_REF"
  if ! as_user git -C "$INSTALL_DIR" merge --ff-only "origin/$REPO_REF" 2>/dev/null; then
    warn "could not fast-forward $INSTALL_DIR to origin/$REPO_REF; building the current checkout"
  fi
else
  as_user git clone "$REPO_URL" "$INSTALL_DIR"
  as_user git -C "$INSTALL_DIR" checkout "$REPO_REF"
fi

info "building the daemon (frontend, then binary)"
as_user_sh "cd $(printf '%q' "$INSTALL_DIR") && make build"
[[ -x "$INSTALL_DIR/bin/taildeploy" ]] || die "make build produced no $INSTALL_DIR/bin/taildeploy"

priv install -o root -g root -m 0755 "$INSTALL_DIR/bin/taildeploy" /usr/local/bin/taildeploy
info "installed /usr/local/bin/taildeploy"

# ---------------------------------------------------------------------------
# 8. Config, state directory, auth key

info "writing $CONFIG_PATH"
priv install -d -o root -g root -m 0755 /etc/taildeploy
if [[ -f "$CONFIG_PATH" && $FORCE -eq 0 ]]; then
  info "keeping the existing $CONFIG_PATH (pass --force to rewrite)"
else
  cfg_tmp="$(mktemp)"
  cat >"$cfg_tmp" <<EOF
# Written by taildeploy hack/provision.sh. Host settings only: the project list
# lives in $STATE_DIR/projects.json and is managed with the CLI or the API.

state_dir     = "$STATE_DIR"
listen        = "$LISTEN_ADDR"
ui_name       = "$UI_NAME"
auth_key_file = "$AUTH_KEY_DEST"
tag           = "$TAG"
poll_interval = "$POLL_INTERVAL"

[gc]
enabled  = true
interval = "1h"
min_free = "1GiB"
EOF
  priv install -o root -g root -m 0644 "$cfg_tmp" "$CONFIG_PATH"
  rm -f "$cfg_tmp"
fi

info "preparing $STATE_DIR"
priv install -d -o "$SVC_USER" -g "$SVC_GROUP" -m 0750 "$STATE_DIR"

HAVE_KEY=0
if [[ -n "$AUTH_KEY_SRC" ]]; then
  [[ -f "$AUTH_KEY_SRC" ]] || die "--auth-key: $AUTH_KEY_SRC is not a file"
  if [[ "$(readlink -f "$AUTH_KEY_SRC")" != "$AUTH_KEY_DEST" ]]; then
    info "installing the auth key to $AUTH_KEY_DEST (0600)"
    priv install -o "$SVC_USER" -g "$SVC_GROUP" -m 0600 "$AUTH_KEY_SRC" "$AUTH_KEY_DEST"
  fi
fi
if [[ -s "$AUTH_KEY_DEST" ]]; then
  priv chown "$SVC_USER:$SVC_GROUP" "$AUTH_KEY_DEST"
  priv chmod 0600 "$AUTH_KEY_DEST"
  HAVE_KEY=1
fi

# ---------------------------------------------------------------------------
# 9. The daemon's systemd user unit

if [[ $NO_SERVICE -eq 1 ]]; then
  info "skipping the service (--no-service)"
else
  info "installing the daemon's user unit"
  as_user /usr/local/bin/taildeploy -config "$CONFIG_PATH" service install

  if [[ $HAVE_KEY -eq 0 ]]; then
    warn "no auth key at $AUTH_KEY_DEST: the daemon cannot register its node"
  else
    if as_user systemctl --user is-active --quiet taildeploy.service; then
      info "restarting taildeploy.service"
      as_user systemctl --user restart taildeploy.service
    else
      info "starting taildeploy.service"
      as_user systemctl --user start taildeploy.service
    fi

    UI_URL=""
    for _ in $(seq 1 30); do
      UI_URL="$(as_user journalctl --user -u taildeploy.service -o cat --no-pager 2>/dev/null |
        sed -n 's|.*taildeploy: ui at \(https\?://[^[:space:]]*\).*|\1|p' | tail -n 1 || true)"
      [[ -n "$UI_URL" ]] && break
      as_user systemctl --user is-active --quiet taildeploy.service || break
      sleep 1
    done
  fi
fi

# ---------------------------------------------------------------------------
# 10. What is left for a human

if [[ $NO_SERVICE -eq 1 ]]; then
  SERVICE_SUMMARY="  service    (not installed: --no-service)"
  LOGS_SUMMARY=""
else
  SERVICE_SUMMARY="  service    taildeploy.service (systemd user unit, enabled)"
  LOGS_SUMMARY="  logs       journalctl --user -u taildeploy.service -f"
fi

cat <<EOF

$BOLD==> taildeploy is installed.$RESET

$SERVICE_SUMMARY
  config     $CONFIG_PATH
  state      $STATE_DIR
  checkout   $INSTALL_DIR
$LOGS_SUMMARY

Manage projects, e.g.:
  taildeploy -config $CONFIG_PATH project add dashboard <clone-url>
  taildeploy -config $CONFIG_PATH project ls

Run the CLI as $SVC_USER, which is where the toolchain and the units live.

EOF

if [[ -n "${UI_URL:-}" ]]; then
  printf '  %sUI%s  %s\n\n' "$BOLD" "$RESET" "$UI_URL"
elif [[ $NO_SERVICE -eq 0 && $HAVE_KEY -eq 1 ]]; then
  warn "the UI node had not reported ready yet; watch it with"
  printf '        journalctl --user -u taildeploy.service -f\n\n' >&2
fi

if [[ $HAVE_KEY -eq 0 && $NO_SERVICE -eq 0 ]]; then
  cat <<EOF
$BOLD==> One step is left: the auth key.$RESET

The daemon starts its own node through tssp and will not come up without a
reusable Tailscale auth key. Install one, then start it:

  sudo install -o $SVC_USER -g $SVC_GROUP -m 0600 <key-file> $AUTH_KEY_DEST
  sudo -u $SVC_USER XDG_RUNTIME_DIR=$RUNTIME_DIR systemctl --user start taildeploy.service

Create the key in the Tailscale admin console (Settings > Keys) with the tag
your ACL grants. Re-running this script with --auth-key does both for you.

EOF
fi

cat <<EOF
$BOLD==> Still yours to do in the tailnet.$RESET

  1. tagOwners for "$TAG", and an ACL grant that reaches it. Deployments come
     up without it; nobody can reach them.
  2. MagicDNS and HTTPS certificates. Without both, tssp falls back to plain
     HTTP on port 80 and the URL you get is not https.
  3. Git credentials for any private project URL, for the user $SVC_USER.
  4. Open the daemon's URL from a second tailnet device: the host that runs a
     node usually cannot reach its own.

Update later by re-running this script (it rebuilds and restarts), or by hand:

  sudo -u $SVC_USER git -C $INSTALL_DIR pull
  sudo -u $SVC_USER make -C $INSTALL_DIR build
  sudo install -m 0755 $INSTALL_DIR/bin/taildeploy /usr/local/bin/taildeploy
  sudo -u $SVC_USER XDG_RUNTIME_DIR=$RUNTIME_DIR systemctl --user restart taildeploy.service
EOF
