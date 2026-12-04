# The node contract this project needs from tssp

`taildeploy` does not drive the `tssp` binary. It imports the library extracted
from tssp, because it is itself the supervisor and wants many nodes in one
process. This file records the interface it needs, so the extraction and this
project do not drift.

## Surface

```go
type Config struct {
    Hostname   string
    Dir        string
    AuthKey    string
    ControlURL string
    HTTPS      string        // "auto" | "on" | "off"
    Tags       []string
    Ephemeral  bool
    Identity   *Identity
    OnLoginURL func(string)  // interactive login, instead of blocking
}

func New(Config) (*Node, error)          // pure: no disk I/O, no lock

func (n *Node) Up(ctx context.Context) error
func (n *Node) Serve(ctx context.Context, h http.Handler) error
func (n *Node) ServeTCP(ctx context.Context, fwds []TCPForward) error
func (n *Node) URL() string
func (n *Node) DNSName() string
func (n *Node) Tags() []string
func (n *Node) TagMismatch() []string
func (n *Node) Close() error
```

## The decisions behind it

**`Up` is separate from serving.** `taildeploy` needs the node's real DNS name
*before* it starts the child, because the child is given `PUBLIC_URL` at
startup. tssp couples node-up with listeners-bound on purpose — its
documentation says `running` is emitted only after both binds, so a supervisor
never advertises a URL that cannot accept a connection. That is a policy of the
supervisor contract, and once this project is the supervisor the policy belongs
here.

**The caller supplies the handler.** This is why `Node` has no `backend_addr`.
A static release is a file server, a process release is a reverse proxy to an
allocated port, and a rebuild is an atomic pointer swap. The handler passed to
`Serve` is stable for the node's whole life; what it points at moves.

**`Serve` wraps the handler with identity internally.** Order must be
strip-then-inject-then-app. If the caller composes it, someone eventually
injects before stripping and hands an app a spoofable login header.

**`ServeTCP` is separate, and a nil handler is an error.** They coexist — the
tssp CLI has `--serve 3000 --tcp 5433=...` — so `Serve(ctx, nil)` conflates "no
HTTP" with "TCP only" and cannot express both.

**No events type, and no watcher.** The only post-`Up` signal needed is `Serve`
returning an error when a listener dies, which is exactly tssp's exit-1
condition. This project reacts by restarting the node and leaving the child
alone, because tearing down the child would discard its data directory and the
viewer's session. The post-`Up` case that most looks like it needs an event — a
name collision getting suffixed — is known at `Up` time and needs no event.

**The lock is taken in `Up`, not in `New`.** `New` computes the sanitized
hostname and derived directory with string work alone, so it has nothing to lock
and stays pure. Locking in a constructor would force every `New` to pair with
`Close` on every error path. And the lock is `flock`, so the OS releases it on
crash, which removes the fail-fast argument. Expose the sanitized name and
directory from `New` so callers can log them before `Up`.

**Errors are typed.** `ErrLocked` distinct from a config error, so this project
can tell "another process holds this node's state directory" apart from "your
config is wrong", and map the latter to a parked deployment.

## The proxy lives in a sibling package, not on Node

```go
// package proxy
func Handler(target *url.URL) http.Handler
```

`taildeploy` always supplies its own handler, but a process release's handler
*is* a reverse proxy, so it needs this code. It must not be duplicated: the
value is the tests. Host preservation, `SetXForwarded` instead of trusting
client headers, `FlushInterval = -1`, and restoring `Connection`/`Upgrade` are
exactly the set that goes subtly different when written twice.

## Not needed by this project

Identity beyond the automatic wrapping, TCP forwards beyond the method existing,
the NDJSON event stream, exit codes, QR rendering, the `--serve`-only
advertisement policy, and one-node-per-process. Those stay in the CLI.
