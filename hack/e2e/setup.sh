#!/usr/bin/env bash
# Create (idempotently) a bare git repository from hack/e2e/app/ with the two
# branches taildeploy deploys by ref: `main` and `feature/x`.
#
# Prints the bare repo path on stdout. Deploy it as `file://<path>` (the e2e
# config template does exactly that). The git reader also accepts the plain
# path; `file://` is used only to be explicit that local URLs are supported.
#
# Usage:
#   setup.sh [work-dir]
#
# `work-dir` is the directory that will contain `repo.git`. It defaults to a
# fresh temporary directory. Passing the same `work-dir` again is idempotent:
# an existing repo that already has both branches is reused unchanged.
#
# Everything here is throwaway: the fixture repo is created at run time from
# hack/e2e/app/, never cloned from anywhere, so no real clone URLs, hostnames,
# or tailnet names appear in any committed file.

set -euo pipefail

HERE="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
APP="$HERE/app"
WORK_DIR="${1:-}"

if [[ ! -d "$APP" ]]; then
  echo "setup.sh: fixture app directory not found: $APP" >&2
  exit 1
fi

if [[ -z "$WORK_DIR" ]]; then
  WORK_DIR="$(mktemp -d "${TMPDIR:-/tmp}/taildeploy-e2e-repo.XXXXXX")"
fi
mkdir -p "$WORK_DIR"
BARE="$WORK_DIR/repo.git"

# Idempotent: reuse an existing repo that already has both refs.
if [[ -d "$BARE" ]] &&
  git --git-dir="$BARE" show-ref --verify --quiet refs/heads/main &&
  git --git-dir="$BARE" show-ref --verify --quiet refs/heads/feature/x; then
  echo "$BARE"
  exit 0
fi

rm -rf "$BARE"
STAGE="$(mktemp -d "${TMPDIR:-/tmp}/taildeploy-e2e-stage.XXXXXX")"
trap 'rm -rf "$STAGE"' EXIT

# Synthetic identity so the throwaway fixture repo has no dependence on this
# machine's git config. `.invalid` is a guaranteed-unused TLD.
export GIT_AUTHOR_NAME="taildeploy e2e"
export GIT_AUTHOR_EMAIL="taildeploy-e2e@example.invalid"
export GIT_COMMITTER_NAME="taildeploy e2e"
export GIT_COMMITTER_EMAIL="taildeploy-e2e@example.invalid"

git init --bare --quiet "$BARE"

# Build history in a throwaway working tree, then push both refs to the bare.
git init --quiet "$STAGE"
cp -a "$APP/." "$STAGE/"
git -C "$STAGE" add -A
git -C "$STAGE" commit --quiet -m "fixture: main"
git -C "$STAGE" branch -M main

git -C "$STAGE" checkout --quiet -b feature/x
sed -i 's#</body>#  <p id="branch">feature/x</p>\n</body>#' "$STAGE/src/index.html"
git -C "$STAGE" commit --quiet -am "fixture: feature/x"

git -C "$STAGE" push --quiet "$BARE" main feature/x

# Point the bare repo's HEAD at main, so `ls-remote --symref HEAD` reports it
# as the default branch. `git init --bare` leaves HEAD on an unborn `master`
# even after main is pushed, and default-branch resolution reads HEAD.
git --git-dir="$BARE" symbolic-ref HEAD refs/heads/main

# A half-created repo must never pass silently.
git --git-dir="$BARE" show-ref --verify --quiet refs/heads/main ||
  { echo "setup.sh: bare repo is missing refs/heads/main" >&2; exit 1; }
git --git-dir="$BARE" show-ref --verify --quiet refs/heads/feature/x ||
  { echo "setup.sh: bare repo is missing refs/heads/feature/x" >&2; exit 1; }

echo "$BARE"
