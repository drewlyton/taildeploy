#!/usr/bin/env bash
# Writes <state_dir>/projects.json for the end-to-end fixture.
#
# The TOML config is host settings only; a project (its source URL and its
# build/run overrides) is daemon data in projects.json. The harness writes the
# fixture entry directly rather than going through `taildeploy project add`,
# because that command sets only name and url — per-project build/run overrides
# are set with the API (`PUT /api/projects/{project}`) or edited in the file.
#
# Usage: write-projects.sh <state_dir> <source_url> [project_name]

set -euo pipefail

state_dir="$1"
source_url="$2"
name="${3:-fixture}"

mkdir -p "$state_dir"
cat > "$state_dir/projects.json" <<JSON
{
  "projects": [
    {
      "name": "$name",
      "url": "$source_url",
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
