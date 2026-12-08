# Phase 1 implementation design

The working contract for the code that delivers the [Phase 1](01-plan.md) exit
criterion: `taildeploy up <repo> <ref>` brings up a real application on a real
tailnet, and `taildeploy down <name>` takes it away. Frozen for implementation.
Any deviation from a signature below is a design change and belongs here, not in
a review comment.

> Superseded in part by [09-decisions.md](09-decisions.md), "v1 has one
deployment kind": the `Kind` types and derivation below are gone. Kept as the
Phase 1 record.

## Scope

In: `config`, `store`, `ports`, `git`, `build`, `units`, `nodes`, `reconcile`,
`cmd/taildeploy`. One `process` deployment, end to end, from a CLI.

Out (do not build): the HTTP API, SSE, the UI, the `static` and `external`
kinds, the poll loop, persistent services, secrets beyond passing an
`EnvironmentFile`. Those are Phases 2, 3, 5, 6.

## Module and dependencies

- Module `github.com/drewlyton/taildeploy`, Go 1.22.
- **One dependency, already added: `github.com/BurntSushi/toml`.** Do not add
  another. Do not touch `go.mod` or `go.sum`.
- Linux only. `internal/lockfile` already exists and uses `flock`; reuse it, do
  not rewrite it.

## The decoupling rule

Below `internal/reconcile`, **no package imports `internal/config`.** Each takes
its own minimal input struct. `reconcile` and `cmd/taildeploy` are the only
places that know about `config`. This is what lets every leaf package be built
and tested in parallel, and it is why the types below are plain.

## Package contracts

### internal/config

```go
type Kind string
const (KindProcess Kind = "process"; KindStatic Kind = "static"; KindExternal Kind = "external")

type Build = spec.Build // {Command, Before []string; Output string}
type Run   = spec.Run   // {Command []string; Ports int; Health string}
type Repo  struct { Name, URL string; Build Build; Run Run; EnvFile string }

type Config struct {
    StateDir string; Listen, UIName, AuthKeyFile, Tag string
    Identity bool; PollInterval time.Duration
    MemoryMax, CPUQuota string; TasksMax int
    Defaults struct{ Build Build; Run Run }
    Repos    []Repo
}

func Load(path string) (*Config, error)          // parse + apply defaults + Validate
func (c *Config) Repo(name string) (Repo, bool)
func (c *Config) Validate() error                // every rule in docs/04-config.md that is pure
func (r Repo) Kind() (Kind, error)               // fallback derivation, first match wins
func DeriveKind(b Build, r Run, port int, subject string) (Kind, error)
```

- Defaults: `listen=127.0.0.1:8080`, `ui_name=taildeploy`, `poll_interval=30s`,
  `memory_max=2G`, `cpu_quota=100%`, `tasks_max=256`, `run.ports=1`.
- Derivation: `run.command` non-empty → process; else `build.output` non-empty →
  static; else `port` set → external; else error naming the subject. `DeriveKind`
  is exported because the reconciler derives the kind from a record, not config.
- Validation: missing/unwritable `state_dir`; missing `auth_key_file` or mode not
  `0600`; `listen` not `host:port`. `Linger` is **not** config's job — it is an
  environment check in `cmd`.
- `state_dir` writable check: create it if missing, then verify by writing a file.

> **Post-Phase-2 change.** `Build` and `Run` are now aliases of `internal/spec`,
> so the config and the deployment record share one shape. The `Service` type and
> `[[service]]` table were removed: they were parse-validated and read by nothing
> outside this package. Deployment creation lives in `internal/deploy`
> ([09-decisions.md](09-decisions.md)), and the CLI invocation is now
> `up <repo> [branch] [--name N]` — the branch is optional and defaults to the
> repo's default branch.

### internal/store

```go
type State string
const (StateBuilding State="building"; StateStarting State="starting";
       StateLive State="live"; StateFailed State="failed"; StateStopped State="stopped")
func (s State) Terminal() bool

type Deployment struct {
    Name, Repo, Ref, Commit, Kind string
    State     State
    Build     spec.Build
    Run       spec.Run
    Ephemeral bool
    URL       string
    Ports     []int
    Tag       string
    Tracked   bool
    Error     string
    CreatedAt, UpdatedAt, BuiltAt time.Time
}

var ErrNotFound = errors.New(...)
var ErrTerminal = errors.New(...)

type Store struct{ ... }
func Open(dir string) (*Store, error)   // dir = <state_dir>/deployments
func (s *Store) Get(name string) (Deployment, error)
func (s *Store) List() ([]Deployment, error)          // sorted by name
func (s *Store) Put(d Deployment) error               // atomic
func (s *Store) Delete(name string) error
func (s *Store) Update(name string, force bool, fn func(*Deployment) error) (Deployment, error)
```

- One file: `<dir>/<name>/deployment.json`.
- `Put` and `Update` write temp-then-rename in the same directory, with `fsync`.
- `Update` takes the process mutex and an `internal/lockfile` on `<dir>/.lock`,
  re-reads the record, calls `fn`, then writes. If the on-disk state is terminal
  and `fn` leaves a non-terminal state, return `ErrTerminal` unless `force`.
- Validate `name` (no `/`, not empty, not `.` or `..`) in every method.

### internal/ports

```go
var ErrNoPorts = errors.New(...)
var ErrBlockChanged = errors.New(...)

type Allocator struct{ ... }
func Open(stateDir string) (*Allocator, error)     // reads <stateDir>/ports.json
func (a *Allocator) Block(name string, n int) ([]int, error)
func (a *Allocator) Assigned(name string) ([]int, bool)
func (a *Allocator) Release(name string) error
func (a *Allocator) Snapshot() map[string][]int
```

- `ports.json` shape: `{"name": [32100, 32101]}`.
- `Block` returns the same block for the same name across calls and processes. If
  the name exists with a different length, return `ErrBlockChanged`.
- Allocation scans upward from `MinPort = 20000`, takes the first base where
  `base..base+n-1` are all unused by any name **and** none is bindable on
  `127.0.0.1`. Persist before returning. `n < 1` → error.
- Guarded by `internal/lockfile` on `<stateDir>/ports.json.lock`; write atomic.

### internal/git

```go
type Mirror struct{ Dir, URL string }
var ErrNoRef = errors.New(...)

func EnsureMirror(ctx context.Context, stateDir, name, url string) (Mirror, error)
func (m Mirror) Resolve(ctx context.Context, ref string) (string, error)
func (m Mirror) RemoteHeads(ctx context.Context) ([]string, error)
func (m Mirror) Checkout(ctx context.Context, sha, dest string) error
```

- Mirror at `<stateDir>/mirrors/<name>.git`, a bare repo. `EnsureMirror` creates
  it or fetches, with `+refs/heads/*` and `+refs/tags/*`.
- `Resolve` uses `git ls-remote <url> <ref>` for `ref`, `refs/heads/<ref>`, and
  `refs/tags/<ref>`; returns `ErrNoRef` if none. Accepts `refs/...` verbatim.
- `Checkout` exports the commit into `dest` **without a `.git` dir** (use
  `git --git-dir=<mirror> archive <sha> | tar -x -C dest`). Fetch `sha` first if
  absent from the mirror. `dest` must be empty or absent.
- Must accept local paths and `file://` URLs — the tests and the local end-to-end
  use them. Shell out to `git`; do not fake it in tests.

### internal/build

```go
type Spec struct {
    Root    string      // <buildsDir>/<repo>/<commit>; marker + meta live here
    Dir     string      // Root/src; the checkout to build in
    Ref     string
    Before  []string    // argv, optional
    Command []string    // argv, optional
    Output  string      // subdir of Dir that is the artifact, optional
    Log     io.Writer   // build output; nil discards
}
type Meta struct { Repo, Ref, Commit string; StartedAt, FinishedAt time.Time }
type Result struct { Dir, OutputDir string; Meta Meta }

func Run(ctx context.Context, buildsDir string, repo, commit string, spec Spec, force bool) (Result, error)
func Exists(buildsDir, repo, commit string) bool
```

- Marker: `<Root>/.built`, written **last**, atomically. `meta.json` before it.
  A `Root` without `.built` is discarded and rebuilt, never reused.
- If `.built` exists and `force` is false, return the existing result without
  running anything.
- Runs `Before` then `Command` in `Dir`, argv (no shell), inheriting the
  environment. Non-zero exit → error including the last lines of output. **On
  failure, do not write `.built`.**
- `OutputDir` is `filepath.Join(Dir, Output)` when `Output != ""`, else `""`.

### internal/units

```go
type Kind string
const (KindProcess Kind="process"; KindStatic Kind="static"; KindExternal Kind="external")

type NodeSpec struct {
    Deployment, Name string
    Port int
    StateDir, AuthKeyFile, Tag string
    Identity, Ephemeral bool
}
func (s NodeSpec) UnitName() string          // taildeploy-<deployment>-node
func RenderNodeUnit(s NodeSpec) (string, error)

type AppSpec struct {
    Deployment, WorkingDir string
    Args       []string
    Env        map[string]string   // PORT0.., PORT, DATA, PUBLIC_URL, PATH
    EnvFile    string
    MemoryMax, CPUQuota string
    TasksMax   int
    Persistent bool
}
func (s AppSpec) UnitName() string           // taildeploy-<deployment>-app
func RenderAppUnit(s AppSpec) (string, error)

func ExpandArgs(args []string, vars map[string]string) []string
func Quote(arg string) string
func Probe(ctx context.Context, port int, health string, timeout time.Duration) error

var ErrUnitNotFound = errors.New(...)
type Manager interface {
    RunNode(ctx context.Context, s NodeSpec) error
    RunApp(ctx context.Context, s AppSpec) error
    Stop(ctx context.Context, unit string) error
    Active(ctx context.Context, unit string) (bool, error)
    Journal(ctx context.Context, unit string, lines int) ([]string, error)
    Remove(ctx context.Context, unit string) error
}
func NewSystemd() Manager
```

- Phase 1 uses **transient** units: `systemd-run --user --unit=<name> --collect
  [--working-directory=DIR] --setenv=K=V ... <argv>`. `Stop..Remove` use
  `systemctl --user`. Match `hack/spike/run-node.sh` and `run-app.sh`; when a
  template changes, change the harness too.
- The node unit `ExecStart` is exactly the flags in
  [03-runtime.md](03-runtime.md): `--serve 127.0.0.1:<Port> --hostname <Name>
  --state-dir <StateDir> --authkey-file <AuthKeyFile> --https auto`, plus
  `--tag` when `Tag != ""` and `--identity` when set. Never `--authkey`.
- `ExpandArgs` replaces `${PORT0}`…`${PORTn-1}`, `${PORT}`, `${DATA}`,
  `${PUBLIC_URL}` (the keys present in `vars`); leaves anything else untouched.
- `RenderAppUnit`/`RenderNodeUnit` produce a **persistent** unit file body
  (`[Unit]`/`[Service]`, `ExecStart` via `Quote`). They are the template the
  persistent path will use; golden tests pin them.
- `Probe`: `health == ""` → TCP accept on `127.0.0.1:<port>`; else `GET` the path,
  ready on 2xx/3xx. Poll until `timeout`, then error.

### internal/nodes

```go
type Spec struct {
    Deployment, Name string
    Port int
    StateDir, AuthKeyFile, Tag string
    Identity, Ephemeral bool
}
type Ready struct{ URL string; Tags []string }
var ErrNotReady = errors.New(...)
var ErrTagMismatch = errors.New(...)

type Manager interface {
    Up(ctx context.Context, s Spec) (Ready, error)
    Down(ctx context.Context, s Spec) error
    Active(ctx context.Context, s Spec) (bool, error)
}
func New(m units.Manager, timeout time.Duration) Manager
func ParseReady(lines []string) (Ready, error)   // pure, tested directly
func CheckTag(configured string, applied []string) error
```

- `Up`: `RunNode`, then read the journal once a second for up to `timeout`
  (default 30s) looking for a line beginning `ready: `. **If it never appears,
  return `ErrNotReady` and leave the node as it is the caller's job to stop.**
- `ParseReady`: `ready: <url>` → `URL`; `tags: a,b` → `Tags` (accept spaces or
  commas). Never compute the URL; it is only ever read.
- `CheckTag`: if `configured != ""` and it is not in `applied`, `ErrTagMismatch`
  naming the configured tag.
- `Down` stops the node unit. `Active` proxies `units.Active`.

### internal/reconcile

```go
type Options struct {
    Config *config.Config
    Store  *store.Store
    Ports  *ports.Allocator
    Units  units.Manager
    Nodes  nodes.Manager
    BuildsDir string
    Logf   func(format string, a ...any)
}
type Orchestrator struct{ ... }
func New(o Options) *Orchestrator
func (o *Orchestrator) Up(ctx context.Context, repoName, ref, name string) (store.Deployment, error)
func (o *Orchestrator) Down(ctx context.Context, name string) error
func (o *Orchestrator) Status(ctx context.Context, name string) (store.Deployment, error)
```

`Up` for `process`, in this order (the [startup order](03-runtime.md), with the
build in front so a failed build never leaves a half-started deployment):

1. Resolve the repo and kind from config. `name` defaults to
   `naming.NodeName(repo, ref)`. Validate it survives as a label.
2. If a record exists, reuse its port block and, if the node is active, its URL.
3. Ensure the mirror, resolve `ref` → commit.
4. If the build is absent, checkout to `<BuildsDir>/<repo>/<commit>/src` and
   build. A build failure marks the deployment `failed` and returns — nothing is
   started.
5. Allocate/reuse the port block.
6. If the node is not already active with a known URL: `nodes.Up`, persist the
   URL, and check the applied tag.
7. Write `starting` with commit, ports, url.
8. Create `<state_dir>/deployments/<name>/data`, build the env map
   (`PORT0`…, `PORT`, `DATA`, `PUBLIC_URL`, `PATH`), expand `run.command`,
   `RunApp`.
9. `units.Probe(PORT0, health, 30s)`.
10. Write `live`, and `built_at`. On any failure from step 7 on, stop the app
    unit, stop the node if this call started it, and write `failed` — but never
    relabel a record a concurrent `down` has already set to `stopped`.

`Down` stops the app unit and the node unit and writes `stopped`, keeping the
record, the port block, and the node state dir so a later explicit revival
(`reconcile.Revive`) reuses the URL. (No command reaches it yet: creation
refuses an existing name; a `resume` verb is future work.)

### cmd/taildeploy

```
taildeploy [-config path] <command> [args]     # TAILDEPLOY_CONFIG, else ./taildeploy.toml
  build <repo> <ref> <dir>    # fetch + build a release; print its path (Phase 0 exit)
  up <repo> <ref> [--name N]  # deploy; print the URL
  down <name>                 # stop; print a note about node-name reaping
  ls                          # NAME STATE URL
  open <name>                 # print the URL
```

- Stdlib `flag` only. On startup, after `config.Load`, run the environment
  preflight: `Linger=yes` for the user (else refuse), `tssp` on `PATH`, state and
  node state dirs writable. Refuse rather than half-start.
- Every command opens the store and allocator from `Config.StateDir`
  (`deployments/`, and `ports.json`).

## Invariants that get a test each

1. A failed build writes no `.built` and never starts anything.
2. An existing port block never moves; a second `Block` call returns it.
3. A terminal state is not overwritten by a concurrent transition.
4. `Up` when the node never reports ready starts no application unit.
5. The URL is never computed — only read from the node and persisted.
6. `down` then an explicit revival reuses the port block and node state (no command reaches the revival yet).
7. `run.command` is expanded to a literal argv; no shell is involved.

## Testing requirements

`go test ./...` and `go vet ./...` pass with no Node. Every package is table
driven at its boundary. `internal/reconcile` is driven entirely by fakes for
`units` and `nodes`; it must not need systemd or a tailnet. `internal/git` uses
real temporary repositories. No sleeps as synchronisation; `-race` clean.

`hack/e2e/run.sh` runs the whole path against real systemd. With
`TAILDEPLOY_E2E_STUB=1` it replaces `tssp` on `PATH` with a stub that prints the
same `ready:` line, so the node unit, the journal read, the startup order, the
application unit, the probe, and `down` are all exercised for real. Only
Tailscale itself is replaced, and the harness says so.
