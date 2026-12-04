# Design

## Why this is small

A deployment platform is mostly ingress: DNS records, TLS certificates, a
reverse proxy, an auth layer, and public exposure. On a tailnet all five are
already solved. The node *is* the address, the certificate comes from the
network, one node per app means no vhost routing, tailnet ACLs are the auth
layer, and nothing is publicly reachable by construction.

What is left is a build, a process, and a node. That is the whole tool.

## The unit of deployment

A deployment is a name, a repo, a ref, a port block, a release, a node, and a
state directory.

Two properties carry most of the value:

**The node is stable.** It comes up once per deployment and outlives every
rebuild, so the URL is stable for the life of the deployment. A rebuild changes
what the node serves, never where it is.

**The handler is swappable.** The node serves a handler that points at the
current release. A static release is a file server over a release directory; a
process release is a reverse proxy to an allocated port. Rebuilding means
building the new release and moving the pointer. Static and process deployments
differ only in what sits behind the pointer, which is why there is one runtime
seam rather than two.

## Where the design came from

`cmd/previewd` on `drew/previewd-deployer` implements this control plane for one
application. Roughly eighty percent of it transfers: the git mirror, the port
allocator, the deployment store, the JSON API, and the shape of the manager. Its
builder and launcher become interfaces. Its log parser is deleted, because it
exists only to scrape a URL out of a child's output and a node reports that as
structured state.

More valuable than the code are the concurrency invariants its manager
documents, each of which was bought with a race: terminal states are
authoritative, the log path takes only the record lock, build completion is an
atomic marker, records are re-read before every state write. They are recorded
in [mvp.md](mvp.md) and should be carried over rather than rediscovered.

## Two things the design decided against

**Containers as the architecture.** previewd rejected them on measurement — no
runtime was installed, and the application required a checkout as its working
directory, so a container would have had to bind-mount one anyway. The
generalized lesson is that containers are a tier, not the shape. v1 is `exec`;
`systemd-run` and containers come later behind the same interface, in that
order, because `systemd-run` buys resource limits and log capture without asking
anyone to install a container runtime.

**Webhooks.** A tailnet-only host cannot receive an inbound webhook at all.
Polling the tracked ref is the only mechanism that works by default, and it has
the useful property that a missed delivery costs nothing.

## Access

Reachability is an ACL on the node's tag. There is no auth code in this tool and
none needed in the app. Identity for the app, when it is wanted later, comes
from the node's `WhoIs` injection rather than a login flow.

Two consequences worth keeping in view. Behind a shared node, one ACL grant
covers everything behind it, so consolidating deployments onto one node trades
per-app access control for a smaller netmap. And deployment hostnames are
derived from repository and branch names, which are published in certificate
transparency logs, so they are publicly enumerable.

## Scale

Each deployment is a node, so each is a peer in every device's netmap and each
counts against the node limit. This is inherent to the model rather than a
defect, and the Tailscale Kubernetes operator has the same property. Twenty
deployments is fine. Two hundred needs path routing behind a shared node, which
in turn needs applications that tolerate a path prefix.
