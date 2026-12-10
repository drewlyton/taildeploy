# Status

The living document. Update it whenever work lands.

## Where the work is

**Phase 2 — API and `serve`, done and verified end to end.** The daemon serves
the JSON and SSE contract in [05-api.md](05-api.md) on its own tailnet node,
and the whole system is drivable with `curl`: create a deployment (201 before
the build), watch it move `building → starting → live` over `/api/events`,
stream its build and app logs, restart/redeploy/stop/delete it, and kill the
daemon while its deployments keep running. [`hack/e2e/run-api.sh`](../hack/e2e/run-api.sh)
is the harness; `TAILDEPLOY_E2E_STUB=1` proves the whole path against real
systemd with only `tssp` stubbed.

Creation was then unified: one receiver (`internal/deploy`) serves both the API
and the CLI; a request carries the build/start scripts, an optional branch
(default branch), an optional name, and ephemerality, and the effective scripts
are persisted in the record so a redeploy reproduces what was asked for. The
unused `[[service]]` config layer was deleted. See
[09-decisions.md](09-decisions.md) ("One creation request; the record carries
build and run").

Config and project data were then split: `taildeploy.toml` is host and operator
settings only, and `<state_dir>/projects.json` holds the project list and its
per-project overrides, managed with `taildeploy project add|ls|rm`
(`internal/projects`, atomic writes under the same lockfile scheme as
`internal/store`). A create resolves the project there and persists the repo URL
in the record, so a redeploy survives the project being removed. `config.Load`
now rejects unknown keys. See [09-decisions.md](09-decisions.md) ("Host config in
TOML; projects in projects.json").

The project list then gained an API write surface — `POST`/`PUT`/`DELETE
/api/projects` and `GET /api/projects/{project}` — so a project and its build/run
overrides are added and edited from the UI instead of only the CLI and the file.
It writes through the same atomic, lockfile-serialized `internal/projects` store,
and a project write is validated with the create path's rules, so an unrunnable
override is refused when it is written. See [09-decisions.md](09-decisions.md)
("Projects are managed over the API, not only the CLI and the file").

**A project, not a repo, is the primitive, done.** `internal/projects` replaces
`internal/repos`, `projects.json` replaces `repos.json`, the API serves
`/api/projects`, the CLI is `taildeploy project add|ls|rm`, and a deployment record
and a create request name a `project`. Flat by design: one project is one
deployable target, so a monorepo is several projects sharing one source. A
project also carries the deployment's lifecycle defaults (ephemeral, temporary,
`ttl_days`). The rename is hard — no compatibility shims — and pre-rename state
is refused rather than migrated: a legacy `repos.json` fails startup and the CLI,
and a record with no project is recorded stopped, so reset the state directory.
Nothing below the port changed. See [11-projects.md](11-projects.md) and the
[09-decisions.md](09-decisions.md) entry of the same name.

**Phase 3 — reconciler, done.** The daemon polls every tracked deployment on
`poll_interval` (`git ls-remote`, build-then-swap, never taking down a working
release for a failed build), recovers on `serve` start (a `live` deployment
whose app unit is not actually active is started from the record; a stale
in-flight state is stopped; `stopped`/`failed` are never revived), and
serializes releases per deployment through one `internal/jobs` slot shared by
the loop and the API. It also asserts at start that a deployment binds only its
own block: a socket inside another deployment's block, or one that is neither
in its block nor in the kernel's ephemeral range, fails the deployment loudly,
while an OS-assigned ephemeral port outside the block is only logged. See [07-reconciler.md](07-reconciler.md) and the
Phase 3 entries in [09-decisions.md](09-decisions.md).

**Phase 4 — UI, rebuilt and wired to the live API.** The React application is
now TanStack Router + Tailwind CSS + shadcn/ui: a live deployments list, a
create form with project and searchable ref pickers and a derived-name preview,
and a detail screen with the URL (copy/open), the actions, and streaming build
and application logs. The stack decision is recorded in
[09-decisions.md](09-decisions.md); [06-ui.md](06-ui.md) describes what was built.

**The frontend moved onto shadcn's base-nova flavor.** `web/components.json`
records style `base-nova`, the `web/src/components/ui` primitives were
regenerated from that registry (Base UI, not Radix), class merging is the `cn`
package re-exported at `@/lib/utils`, and the `@/*` alias is set in
`tsconfig.json` and `vite.config.ts`. `clsx`, `tailwind-merge`, and every
`@radix-ui/*` package are gone; `shadcn` is dev-only. The OS-driven dark mode is
kept deliberately — the CLI's `@custom-variant dark` and `.dark` block are
dropped, because no ancestor ever sets `.dark` here and the variant would break
the generated components' `dark:` utilities. The two decisions are recorded in
[09-decisions.md](09-decisions.md) ("The UI primitives are shadcn's base-nova
flavor...", "Dark mode stays on `prefers-color-scheme`...").

**The navigation shell is now the shadcn Sidebar.** The top header and its
inline nav were replaced by the registry's `Sidebar` (added with
`npx shadcn@latest add sidebar -y -o`, which also brought `sheet`, `tooltip`,
`separator`, `skeleton`, and `use-mobile`). `App.tsx` renders
`TooltipProvider` → `SidebarProvider` → `Sidebar collapsible="icon"` →
`SidebarInset`: no header, the three destinations (`/` "Deployments", `/new`
"New deployment", `/projects` "Projects") as `SidebarMenuButton`s whose active
state comes from the router
and whose anchor is the button's `render={<Link … />}`, and the `/api/me`
identity plus the collapse trigger sharing a `SidebarFooter`. The app
bar that opens the mobile Sheet is `md:hidden`, so a wide viewport has no bar at
all. The collapsed choice is cookie-persisted
(read back by `initialSidebarOpen`, since the generated provider only writes it).
Dark mode stays OS-driven and there is no user menu. See
[09-decisions.md](09-decisions.md) ("The navigation shell is shadcn's Sidebar").

**The Deployments screen is a card grid.** The home list is a responsive grid
of cards (one column on narrow screens, two from `lg`): the name with the state
badge at the right of that same line, a project badge (and the commit, when the
branch line carries the ref), a branch line in monospace with the age on its
right, then, below the rule, the URL on the left and a **Visit** button on the
right. A failed deployment keeps its error on the card and a temporary one
keeps its countdown, so the list still answers both while scanning. The
newest-first sort, the empty state, and the retry alert are unchanged; the
skeleton was rebuilt to the same shape. The state badge has no minimum width
any more, so it hugs its label. A card is exactly two links: the block above the
rule opens the deployment's own screen, and the strip below it opens the
deployed URL in a new tab.

**The create form now leads with its default path.** Project and Branch stay
visible; the build and start commands, the environment rows, the name override,
and the ephemeral/temporary toggles moved behind one closed-by-default **Custom
options** `Collapsible` (`npx shadcn@latest add collapsible -y -o`). Only a
project is required and every revealed field has a server-side fallback, so
project + branch + Deploy is a complete request. The closed trigger still counts
the non-default values inside, so collapsing does not hide a value the user set;
the section is forced open while an inner field is invalid, and a close request
is ignored while that is true, so Deploy is never disabled with its reason hidden
and the section never snaps shut as the field is fixed. See [06-ui.md](06-ui.md).

**Action feedback is now a toast.** A user action that succeeds — create a
deployment, redeploy, restart, resume, stop, delete — raises a Base UI Toast, added
from the base-nova registry with `npx shadcn@latest add toast -y -o` and
rendered once in `main.tsx`, above the router, so the confirmation survives the
navigation create and delete perform. Toasts are success-only: a failed action
keeps its persistent destructive `Alert`, and the URL field's Copy keeps its
inline "Copied" label. See [09-decisions.md](09-decisions.md) ("Confirmation
toasts are Base UI's Toast, above the router") and [06-ui.md](06-ui.md).

**The first real tailnet run — done, including the rebuilt UI.** With a real
auth key and a real node, three deployments of one internal repository were
driven entirely from the browser: create (project, searchable ref, argv commands,
env, ephemeral), watch `building → live` over `/api/events`, open the URL from a
second device, stream both logs, redeploy, stop, delete, and recreate. The
second device reached every node URL and the daemon's own UI. Two things only a
real run shows held: the three instances ran isolated, each with its own port
block and its own WebFinger port (`-webfinger-addr 127.0.0.1:${PORT3}`), and
every node carried the applied tag `tag:dev-preview`.

A preview's panel is now built in **development mode** (see
[09-decisions.md](09-decisions.md), "A preview serves a development build of the
panel"), so a preview behaves like a local `devcontrol` rather than like
production. The mode is a per-project `projects.json` build setting.

Two record-keeping bugs surfaced on that run and are fixed: the record keeps the
tag the node actually applied (not only the configured one), and a reused
release records the commit's real build time instead of a zero timestamp.

**Cleanup — dead code and drift removed.** An audit removed the speculative
surfaces that had accumulated: the unbuilt persistent-systemd-unit renderer in
`internal/units` (reachable only from its own tests), the unreached
`Orchestrator.Revive`, `ports.Allocator.Assigned`, and the frontend's unused
component exports. It also collapsed real duplication — four atomic-write
copies and two writable-dir probes into `internal/fsutil`, four build/run merge
layers into `spec.MergeBuild`/`MergeRun`, two name validators into
`naming.ValidateName`, and two orchestrator wirings into one. `internal/git`'s
`Mirror` type became `Remote` (it no longer mirrors anything), and the two
superseded phase design docs (`docs/11`, `docs/12`) were deleted. Nothing
observable changed; `deadcode` and `staticcheck` are clean.

**Resume — done, and verified end to end.** A deliberately stopped deployment
can now be brought back explicitly: `POST /api/deployments/{name}/resume`,
`taildeploy resume <name>`, and the UI's Resume button, all through one seam.
`Orchestrator.BeginResume` atomically claims the stopped record
(`stopped → building`, the only write in the system that may leave `stopped`)
and `Orchestrator.Resume` then converges it through the same `up` every other
path uses, so the node, port block, and URL are reused and the URL does not
change. The poll loop and recovery still never revive a stop (pinned by
tests). The earlier cleanup removed an unreachable `Revive` that threaded a
flag into `up`; this re-adds revival against a real need, behind an explicit
claim rather than a parameter. See [09-decisions.md](09-decisions.md) ("A
converge never revives a stop; revival is explicit"), [05-api.md](05-api.md),
and [07-reconciler.md](07-reconciler.md).

**Temporary deployments and reboot survival — done.** A deployment may now be
created *temporary* with a lifetime in days (`ttl_days`, default 7; `temporary`
is off by default). The record carries the deadline; the poll loop stops an
expired temporary deployment through the shared per-name job slot — so a build
or swap in flight settles first — without deleting anything, and the stopped
deployment is brought back with the same `Resume` above, which reuses its node
and URL. Non-temporary deployments survive a reboot: the daemon is installed as
an enabled systemd user unit (`taildeploy service install`), and
`reconcile.Recover` re-drives every non-temporary deployment meant to be up
through the same `up` path a create uses, while a temporary one is honestly
recorded `stopped`. The UI has a Temporary toggle with a days field and shows
when a deployment will expire. See [09-decisions.md](09-decisions.md) ("A
temporary deployment expires...", "Reboot: an enabled daemon recovers...").

**The projects management screen — done.** Projects are now managed from the
UI, not only the CLI and the API. A third sidebar destination, **Projects**,
leads to `/projects`, a list of the effective picture a create inherits (the
declared build/run fields, the lifecycle defaults) with Edit and Delete per
project (and the name linking to the project's own screen); `/projects/new` and
`/projects/$name/edit` share one `ProjectForm`. The form
edits the whole entry, because `PUT` is a whole-entry replacement, and its
lifecycle fields are tri-state selects — inherit / always on / always off — so
"inherit the constant" stays distinct from an explicit `false`. The name is
editable on create only: `PUT` cannot rename. Delete confirms and says the
deployments made from a project keep running. The deployment create form's
no-projects hint and the detail screen's project value link back to the layer.
One accepted limitation: a project named `new` is shadowed by `/projects/new`
and cannot be viewed or edited. See [06-ui.md](06-ui.md) and the Stage C notes in
[11-projects.md](11-projects.md).

**The navigation now lists projects, and a project is its own screen — done.**
The sidebar is **All deployments** (`/`), **Projects** (`/projects`) with one
entry per project beneath it and an **Add project** entry at the foot of that
list, and **New deployment** (`/new`). A project entry
opens `/projects/$name` — the project's title, its deployments, and a
**Configure** button to the editor, which moved to `/projects/$name/edit`. The
deployments screen gained a project filter on the left of a search box; the
search is `fuse.js` over the deployment name and branch, and the filter offers
only projects that actually have deployments. `/new` accepts `?project=` to
preselect the project, which the project screen's empty state uses. See
[06-ui.md](06-ui.md) and [09-decisions.md](09-decisions.md) ("Projects are listed
in the sidebar, and a project is its own screen", "Client-side search and
filtering with fuse.js").

**Deployments is the home route — done.** `/` renders the deployments list,
now labelled **Deployments**, and the project list is back at `/projects`. The
sidebar is **Deployments** first, then **Projects** (with its per-project
entries and **Add project**); the **New deployment** entry is gone, and the
Deployments screen's own primary button — now with a plus icon — is the way to
create one. `/deployments` redirects to `/` so the URL that was live still
lands somewhere. Every "back to deployments" link points at `/`; every "back
to projects" link at `/projects`. See [06-ui.md](06-ui.md) and
[09-decisions.md](09-decisions.md) ("Deployments is the home route; the project
list moves back to `/projects`").

**The create-deployment form is a modal — done.** **New deployment**, on the
Deployments screen and on a project's empty state, opens a dialog
(`components/NewDeploymentDialog.tsx`) instead of navigating to `/new`, which
now redirects to `/`. The dialog takes the project to preselect as a prop, so
the form no longer carries a search parameter. See [06-ui.md](06-ui.md) and
[09-decisions.md](09-decisions.md) ("The create-deployment form is a modal, not
a route").

**A project declares its own build and run; the host has no command default —
done.** `[defaults.build]` is gone and `[defaults.run]` carries only `ports` and
`health`, so the effective scripts are the create request's over the project's and
nothing else. `run.command` is now required: the API refuses a project write
without one (`deploy.ValidateRun`) and the project form requires it, while
`build` stays optional — absent means no build step — and the form says so. That
is why the project form no longer says "Left empty, the host default is used".
The command fields' long copy was folded behind a per-field **Help**
disclosure (`components/CommandHelp.tsx`), shared by the project editor and the
deployment dialog so the two cannot drift. See [04-config.md](04-config.md),
[05-api.md](05-api.md), and [09-decisions.md](09-decisions.md) ("No host build or
run command: a project declares its own scripts").

**The port count is gone from the project — done.** Every deployment now reserves
the same `port_block` (default 16) ports. `run.ports` left `spec.Run`, the project
entry, the create request, and the project form, because a user should not have to
know how many ports an application opens; `PORT0`…`PORTn-1` are always available
to the process. The size is a host setting. `ports.Block` honours a requested size
only on the first allocation, so an existing block is never resized — that is what
lets `port_block` change without moving `PORT0` and re-pointing a node. See
[04-config.md](04-config.md) and [09-decisions.md](09-decisions.md) ("The port
block is a fixed host size, not a per-project count").

The state tree a build works in is no longer writable by others. The daemon asks
for umask `0022` at startup, clears the group- and other-write bits on every
directory it creates — including the ones `git clone` brings into being on its
way to a release root — and clears the directories above a release root that
the operator made, because a toolchain's check on `TMPDIR` covers every ancestor
and a login umask of `002` leaves those `0775` too. That is where a build's
scratch directory lives, and so where the process umask had quietly been
deciding whether a toolchain could use its `TMPDIR` at all. See
[03-runtime.md](03-runtime.md) ("Directory modes") and
[09-decisions.md](09-decisions.md) ("The state tree is not writable by
others").

Builds also stopped re-storing the world for every commit. A release is a
checkout at its own path, so the go command's objects embedded that path, which
put it in the shared build cache's key: a new commit recompiled and re-stored
everything even where not one line had changed — about 1.8 GB per commit — and
the toolchain's age-based trim never gave any of it back. Every build step now
runs with `-trimpath`, so an unchanged package is a cache hit whichever commit
is being built; on the monorepo that measured 249 s and +2.87 GB cold, then 12 s
and +2.4 MB at a second path, for a byte-identical binary. See
[09-decisions.md](09-decisions.md) ("A build runs with -trimpath").

The reconciler also stopped discarding a release that another deployment is
running. A redeploy of a commit read "not built" before it waited for the global
build lock, and a forced rebuild acted on that reading even after another
deployment had built the release: it removed and re-cloned the tree, and the
running application — which finds its own source with `git rev-parse
--show-toplevel` — lost its checkout underneath itself and exited, leaving the
record `live` with no unit behind it. The marker is now read again under the
lock, so a release that exists is only ever rebuilt in place. `restart` was the
other half of the same incident: the application units are transient with
`--collect`, so a crashed application leaves no unit to restart and the endpoint
answered `500`; it now starts the deployment from its record, the path startup
recovery already took. See [09-decisions.md](09-decisions.md) ("A release that
exists is never discarded", "A restart with no unit starts from the record").

## Done

| Thing | State |
|---|---|
| Specification and work plan | `docs/00`–`docs/10`. Settled. |
| Architecture validated end to end | `hack/spike/`, numbers in [10-spikes.md](10-spikes.md). |
| `internal/naming` | Written and tested. 4893 real branch names, zero collisions. |
| `internal/config` | TOML **host** settings, the run health path, the port block, strict parsing (unknown keys rejected), validation. |
| `internal/projects` | The project list: `<state_dir>/projects.json`, atomic writes under a lockfile, add/update/get/list/remove. |
| `internal/spec` | The shared `Build`/`Run` value types and the one merge (`MergeBuild`/`MergeRun`) that layers them (leaf). |
| `internal/store` | Deployment records (including project URL, build/run/ephemeral, temporary/ttl_days/expires_at), atomic writes, terminal-state authority. |
| `internal/deploy` | The one creation receiver: request → resolved branch/name/ports → `building` record. |
| `internal/fsutil` | The one atomic file write and the writable-dir check the state stores share. |
| `internal/ports` | A stable contiguous block per deployment, persisted. |
| `internal/git` | Exact ref resolution (ls-remote) and a depth-1 fetch of the one ref a build needs. |
| `internal/build` | Build to a release, atomic `.built` marker, scratch inside the release root. `List` enumerates releases for the collector. |
| `internal/gc` | Reference-only release garbage collection: a release is deleted only when no record and no build in flight refers to it. Pure `Plan` plus a `Sweep` that renames into `trash/` before removing. |
| `internal/units` | Transient systemd control, the readiness probe, and listener discovery. |
| `internal/nodes` | Node lifecycle; reads the URL and the applied tags from the journal. |
| `internal/reconcile` | The one "make it live" path: build, node, app, probe, live. Plus the poll loop (`Converge`), the TTL reaper (`StopExpired`), crash recovery (`Recover`), the explicit revival (`BeginResume`/`Resume`), the per-name `Loop`, and the release sweep (`SweepReleases`) run at startup and on `gc.interval`. |
| `cmd/taildeploy` | `build`, `up`, `down`, `resume`, `ls`, `open`, `project` (`add`/`ls`/`rm`), `service` (`install`/`uninstall`), and `serve` (the daemon on its own node), with a Linger/tssp preflight. |
| `hack/e2e/` | The fixture project and the driver. Verified: a real node, reached from a second device. Offline mode (stub node) exercises the whole path against real systemd. |
| `internal/web` + `web/` | The embedded SPA, served at the daemon; the Vite dev server is reverse-proxied under `-tags dev`. The screens are wired to the live API: all deployments (project filter + `fuse.js` search by name/branch), create, detail (TanStack Router + Tailwind + shadcn/ui, base-nova over Base UI), including the temporary/expiry toggle and the resume/redeploy/restart/stop/delete actions, plus the projects management screen (list, create, edit) with tri-state lifecycle defaults and a per-project deployments screen with a Configure button. |
| `internal/api` | The JSON and SSE contract in [05-api.md](05-api.md), plus async create/redeploy/resume, project management (`POST`/`PUT`/`DELETE /projects`, `GET /projects/{project}`), identity gating, and lock-free log streaming. |
| `internal/events` | The one best-effort SSE fan-out hub; slow subscribers dropped, never blocking. |
| `internal/jobs` | The per-name serialized job runner behind async create/redeploy/resume. |
| the daemon's own node | `taildeploy serve` starts its own node through `internal/nodes`, reads its URL once, serves API + UI, and shuts down gracefully leaving deployments running. |
| `hack/e2e/run-api.sh` | The curl-driven Phase 2 harness: create and manage deployments, list projects and refs, live state watching over SSE, log streaming, and deployments surviving the daemon. |
| `hack/e2e/run-poll.sh` | The Phase 3 harness: a poll swap that keeps the URL, a failed build that leaves the release up, and a mid-build kill that recovery converges. |

## Not started

- secrets, honest deletion (Phase 6)

A second deployment kind is not planned. v1 has exactly one: a process on an
allocated local port. See Phase 5 in [01-plan.md](01-plan.md).

## Next three things

1. **Secrets.** The deployment env file (`EnvironmentFile=`) is wired, but
   nothing creates it; the first *internal service* that needs one is blocked on
   an operator-facing way to write it.
2. **Honest deletion.** A stopped node is not logged out, so control holds its
   name for roughly an hour; the UI says so, but a deployment deleted and
   recreated in that window gets a different URL.
3. **A recorded decision before any second kind.** If `static` or `external` is
   ever wanted, it starts as an entry in [09-decisions.md](09-decisions.md) and a
   real requirement, never a stub. Until then, v1 keeps one kind.

## Open questions

| Question | Why it matters | Where |
|---|---|---|
| Where do application secrets come from? | Blocks the first *internal service*. `EnvironmentFile=` is wired, but nothing creates the file. Non-secret `run.env` is declarable in config; secrets are not, deliberately. | [04-config.md](04-config.md) |

## Known gaps

- **systemd never resolves `ExecStart`'s first token against `WorkingDirectory`.**
  A `run.command` that runs a built artifact must say where the artifact is:
  `${RELEASE}/<binary>` (the release root, where a build's `-o ../x` lands) or
  `${SRC}/<script>` (the checkout), never `../<binary>`. Creation refuses a
  relative first token with a `422`; a record created before the rule keeps
  working untouched.
- **Reachability is verified by hand, from a managed device.** It cannot be
  checked from the host running the node (the host cannot resolve its own node)
  and it cannot be checked in CI. Do not build a fake for it; verify by hand and
  say that you did.
- **Deletion is not prompt.** A stopped node is not logged out, so control holds
  its name for roughly an hour.
- **Release GC has no CLI.** The collector runs at daemon startup and every
  `gc.interval`; there is no `taildeploy gc` to sweep or preview a sweep by
  hand. The sweep logs one line per run.
- **The build takes minutes per commit** and nothing optimises it. Deliberate;
  see [09-decisions.md](09-decisions.md).
- **`PATH` is captured from the daemon's environment.** Correct for the CLI;
  under `serve` it is the service's `PATH`, which the operator must configure.
- **Journal reads are invocation-scoped for a reason.** Journal history survives
  a stop and start of a unit, so reading the `ready:` line without
  `_SYSTEMD_INVOCATION_ID` once reported a URL for a node that never joined. Do
  not widen that read. The one deliberate exception is the *application*
  stream's log endpoint: once its unit has stopped (or its scoped read is empty
  and it is not running) it falls back to the by-unit read `journalctl -u
  <unit>` does, so a failed deployment stays diagnosable. The node's
  ready/tags read never takes that path.
- **`hack/e2e/` and `hack/spike/` must not gain repository-specific values.** Real
  hostnames, clone URLs, and key paths go in `local/`, which is gitignored.
