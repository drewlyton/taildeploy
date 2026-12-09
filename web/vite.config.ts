import { fileURLToPath } from 'node:url'
import { defineConfig } from 'vite'
import react from '@vitejs/plugin-react'
import tailwindcss from '@tailwindcss/vite'

// Output lands inside internal/web so the Go package can embed it: go:embed
// cannot reach outside its own directory.
//
// emptyOutDir is off on purpose. The embed directory holds a committed
// placeholder so `go build ./...` compiles on a machine with no Node, and
// emptying the directory on every build would delete it. Stale hashed assets
// left behind are harmless and gitignored.
export default defineConfig({
  plugins: [react(), tailwindcss()],
  // The `@/*` alias must match tsconfig.json's `paths` so the shadcn registry's
  // imports typecheck and bundle. There is no `baseUrl`: TypeScript 7 removed
  // it, so both sides resolve `@/` to `web/src` explicitly.
  resolve: {
    alias: {
      '@': fileURLToPath(new URL('./src', import.meta.url)),
    },
  },
  build: {
    outDir: '../internal/web/dist',
    emptyOutDir: false,
    sourcemap: false,
  },
  server: {
    port: 5173,
    strictPort: true,
    // In development the daemon runs with -tags dev and reverse-proxies to this
    // server, so /api is same-origin either way. If server-sent events ever
    // buffer here, add a `configure` hook that sets a no-transform cache-control
    // on text/event-stream responses.
    proxy: {
      '/api': {
        target: 'http://127.0.0.1:8080',
        changeOrigin: false,
      },
    },
  },
})
