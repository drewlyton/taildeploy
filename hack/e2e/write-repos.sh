#!/usr/bin/env bash
# Writes <state_dir>/repos.json for the end-to-end fixture.
#
# The TOML config is host settings only; a repository and its build/run
# overrides are daemon data in repos.json. The harness writes the fixture entry
# directly rather than going through `taildeploy repo add`, because the `repo`
# command sets only name and url — per-repo build/run overrides are edited in
# the file.
#
# Usage: write-repos.sh <state_dir> <repo_url> [repo_name]

set -euo pipefail

state_dir="$1"
repo_url="$2"
name="${3:-fixture}"

mkdir -p "$state_dir"
cat > "$state_dir/repos.json" <<JSON
{
  "repos": [
    {
      "name": "$name",
      "url": "$repo_url",
      "build": {
        "command": ["node", "build.mjs"]
      },
      "run": {
        "command": ["node", "server.mjs"],
        "ports": 1,
        "health": "/"
      }
    }
  ]
}
JSON
