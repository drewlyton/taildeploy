# The first real workload

The first application this has to deploy is a Go service with an embedded web
UI. It is not a static site, and it is not a single-port service, so it exercises
the process runtime rather than the static one.

Its shape, which is what the config has to express:

- **It needs a checkout as its working directory.** It resolves its repository
  root at startup and exits if the working directory is not one, so the child
  must run from a kept checkout rather than from an installed binary.
- **It has a build step before the build.** Its web UI is built by a separate
  tool into a gitignored directory, and the service then embeds it. So the build
  is two commands, and the first one must run before the second.
- **It takes a block of ports, not one.** Its internal listeners are configured
  by flags, so the allocator hands out a block and the run command templating
  refers to individual ports. At least one of those listeners binds the wildcard
  address rather than loopback.
- **It needs its public URL at startup.** The URL is used for redirects and
  absolute links, so it must be known before the process starts, which is why
  the node comes up first and the DNS name is read back.
- **It carries flags that exist only because of how it was deployed before.**
  One disables a development server that would otherwise be proxied to and
  produce 502s. One disables a policy proof file that is written non-atomically
  next to the executable, which two deployments of the same commit would race.

All of that is configuration, not code:

```toml
[[repo]]
name  = "first-workload"
url   = "git@git.example.internal:team/app.git"
ports = 10
build = "./tool/go run ./misc/build-ui ui/ && ./tool/go build -o ../app ./cmd/app"
run   = "./app --dir=$DATA --addr=localhost:$PORT0 --internal-addr=localhost:$PORT1 --worker-port=$PORT2 --url=https://$PUBLIC_URL --webdev=off"
env   = { DISABLE_DEV_SERVER = "false" }
health = "/"
```

Two notes carried over from an earlier spike of the same workload, both of which
the deployed flags above are working around:

- a fresh data directory per deployment avoids a first-run sign-in being pinned
  to whatever identity provider created it, so a deployment must not reuse a
  data directory across a provider change
- the readiness signal is a TCP accept on the main port, not the appearance of a
  particular line in the log

The real instance of this, with its actual hostnames and paths, belongs in a
gitignored local config rather than in this repository; see
[AGENTS.md](../AGENTS.md).
