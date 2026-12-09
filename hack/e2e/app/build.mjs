#!/usr/bin/env node
// Build step for the e2e fixture: a real (if tiny) build that reads a source
// file and writes a dist/ directory. Uses only the Node standard library.
//
// This is what `hack/e2e/taildeploy.toml` runs as `["node", "build.mjs"]`.

import { mkdir, readFile, rm, writeFile } from "node:fs/promises";
import { dirname, join } from "node:path";
import { fileURLToPath } from "node:url";

const here = dirname(fileURLToPath(import.meta.url));
const srcDir = join(here, "src");
const srcFile = join(srcDir, "index.html");
const distDir = join(here, "dist");
const distFile = join(distDir, "index.html");

// The sentinel that `hack/e2e/run.sh` greps for in the served page. If you
// change it, change run.sh too.
const MARKER = "taildeploy-e2e-build-marker:v1";

// A real build step: read the source, render it, write the artifact.
const template = await readFile(srcFile, "utf8");
const builtAt = new Date().toISOString();
const rendered = template
  .replaceAll("__BUILD_MARKER__", MARKER)
  .replaceAll("__BUILT_AT__", builtAt);

await rm(distDir, { recursive: true, force: true });
await mkdir(distDir, { recursive: true });
await writeFile(distFile, rendered, "utf8");

console.log(`built ${distFile} (marker ${MARKER}, at ${builtAt})`);
