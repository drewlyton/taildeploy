#!/usr/bin/env node
// Start step for the e2e fixture: serve dist/ over HTTP on 127.0.0.1:$PORT0.
// Uses only the Node standard library. Prints PUBLIC_URL from the environment
// at startup, exactly the way a real application would consume it.
//
// This is what `hack/e2e/taildeploy.toml` runs as `["node", "server.mjs"]`.

import { createReadStream } from "node:fs";
import { stat } from "node:fs/promises";
import { createServer } from "node:http";
import { dirname, join, normalize, extname } from "node:path";
import { fileURLToPath } from "node:url";

const port = Number(process.env.PORT0);
if (!Number.isInteger(port) || port <= 0) {
  console.error("server.mjs: PORT0 must be a positive integer");
  process.exit(1);
}

const here = dirname(fileURLToPath(import.meta.url));
const distDir = join(here, "dist");
const publicURL = process.env.PUBLIC_URL || "";

const types = {
  ".html": "text/html; charset=utf-8",
  ".css": "text/css; charset=utf-8",
  ".js": "text/javascript; charset=utf-8",
  ".json": "application/json",
  ".svg": "image/svg+xml",
  ".txt": "text/plain; charset=utf-8",
};

const server = createServer(async (req, res) => {
  if (req.method !== "GET" && req.method !== "HEAD") {
    res.writeHead(405).end();
    return;
  }

  // Resolve the request path inside dist/, refusing paths that escape it.
  const pathname = (req.url || "/").split(/[?#]/)[0];
  const rel = pathname === "/" ? "index.html" : pathname.replace(/^\/+/, "");
  const file = normalize(join(distDir, rel));
  if (file !== distDir && !file.startsWith(distDir + "/")) {
    res.writeHead(403).end();
    return;
  }

  try {
    const st = await stat(file);
    if (!st.isFile()) {
      throw new Error("not a regular file");
    }
    const type = types[extname(file).toLowerCase()] ?? "application/octet-stream";
    res.writeHead(200, { "Content-Type": type, "Content-Length": st.size });
    if (req.method === "HEAD") {
      res.end();
      return;
    }
    createReadStream(file).pipe(res);
  } catch {
    res.writeHead(404, { "Content-Type": "text/plain; charset=utf-8" });
    res.end("not found\n");
  }
});

server.listen(port, "127.0.0.1", () => {
  // Start-up evidence: the application saw its public URL, and which port it
  // was told to bind. The e2e harness reads its own journal rather than this,
  // but the line makes the fixture honest on its own.
  console.log(`fixture serving 127.0.0.1:${port} -> ${distDir}`);
  console.log(`public URL: ${publicURL || "(unset)"}`);
  console.log(`PORT0=${port} PORT=${process.env.PORT || ""} DATA=${process.env.DATA || ""}`);
});
