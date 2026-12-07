# taildeploy e2e fixture application

A deliberately tiny repository in the shape of a static site, used by
`hack/e2e` to exercise the whole taildeploy chain: a real **build** step and a
real **start** step, with no external dependencies (Node standard library only).

| File | Role |
|---|---|
| `src/index.html` | The source page. |
| `build.mjs` | The `build` script in `package.json`. Reads `src/index.html`, renders it, and writes `dist/index.html` with a build marker (`taildeploy-e2e-build-marker:v1`) and a timestamp injected. |
| `server.mjs` | Serves `dist/` over HTTP on `127.0.0.1:$PORT0` using only the Node standard library. Prints `PUBLIC_URL` from its environment at startup. |

`hack/e2e/setup.sh` commits this directory into a throwaway bare repository
with `main` and `feature/x` branches; `feature/x` adds a
`<p id="branch">feature/x</p>` element so the two refs are distinguishable.
Nothing here is committed to the taildeploy repository beyond these fixture
files themselves.

Try it by hand:

```sh
node build.mjs
PORT0=39999 node server.mjs   # then, in another shell:
curl http://127.0.0.1:39999/
```
