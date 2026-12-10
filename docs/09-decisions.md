# Decisions

Settled. Changing one of these is a design change and needs an entry here
explaining what replaced what and why.

---

## The project is named taildeploy

**Decision.** The project, its binary, its Go module, its config file, its
environment-variable prefix, and its systemd unit prefix are all `taildeploy`.
It was called `tailsite` for part of Phases 4 and 5; this reverts the name.

**Why.** It says what the tool does — it deploys a project to the tailnet — and
it is the repository's own name.

**What changed.** Module path `github.com/drewlyton/taildeploy`; the command at
`cmd/taildeploy`; the config `taildeploy.toml` and `$TAILDEPLOY_CONFIG`; the
example `taildeploy.toml.example`; every CLI/daemon variable under
`TAILDEPLOY_*` (including the harness's `TAILDEPLOY_E2E_STUB`); the transient
unit names `taildeploy-<deployment>-node` / `-app`; the default `ui_name`; the
naming package's empty-name fallback; and the UI's default label and page
titles. `tssp` — the separate external tool that registers and fronts each node
— keeps its name, and `hack/e2e/stub-tssp/` is unchanged except for the paths it
reads.

**Cost.** Nothing migrates on its own. A host with pre-rename state is left
with orphaned `tailsite-*` units, an ignored `tailsite.toml`, and a
`TAILSITE_*` environment nothing reads; at Alpha a real deployment is recreated
rather than migrated. The module path resolves only once the GitHub repository
is renamed to match.

---

## Go for the daemon

**Decision.** The daemon and CLI are Go.

**Why.** The artifact is an `ExecStart=` in a systemd unit on a box an operator
provisions. Go produces one 6.7 MB file with zero external dependencies; the
TypeScript equivalent needs a 932 MB runtime installed, or an embedded runtime
that is larger and less proven for a long-lived daemon. The daemon holds an auth
key that can register nodes and shells out to `systemctl`, so a near-zero
dependency surface is a security property, not just taste.

**Cost.** Two things TypeScript would do better: the state machine and config
variants would be discriminated unions with exhaustive checks, and config
validation would come from a schema library rather than hand-rolled code. Both
are small and neither changed the outcome.

**Revisit if** the UI ever becomes the product and the daemon shrinks to a job
runner. The seam is the JSON API; moving the UI to TypeScript costs nothing on
the daemon side.

---

## React for the UI

**Decision.** A Vite + React + TypeScript single-page application, embedded in
the Go binary.

**Why.** Requested, and the management surface outgrew one page: a list with
live state, a project-and-ref picker over thousands of refs, per-deployment logs,
and a detail view with actions. Hand-rolling that with inline JavaScript would
mean reimplementing caching, polling, and invalidation badly.

**Cost — this reverses an earlier decision.** The design previously specified
one HTML file with no build step, precisely to avoid a second toolchain. That
is now gone: the repository has Node, npm, Vite, and a build that must run
before the binary is useful.

**Mitigation.** `go build ./...` and `go test ./...` must still work with no
Node installed. This is achieved with a committed placeholder in `web/dist` and
a `//go:build !dev` / `//go:build dev` split in `internal/web`. The frontend
build is a prerequisite for shipping, never for compiling or testing.

---

## TanStack Router, Tailwind CSS, and shadcn/ui for the UI

**Decision.** The React application is built on TanStack Router (typed,
history-based routes; the three routes are code-defined, with no file-based
codegen), Tailwind CSS v4 (utility classes over the design tokens in one
stylesheet), and a small, hand-written subset of shadcn/ui components (Button,
Badge, Card, Input, Label, Checkbox, Dialog, Select, Alert) over Radix
primitives.

**Why.** The earlier line in [06-ui.md](06-ui.md) — "plain CSS, no Tailwind, no
component library, until a decision says otherwise" — was a placeholder for
this decision, not an argument against it. The surface is three screens that
repeat the same controls: a state badge that must be a live region, a table row
that is both clickable and keyboard navigable, a destructive-action modal that
must trap focus, and a refs picker that must stay responsive over thousands of
heads. Hand-rolling accessible dialog/select/checkbox behaviour is exactly the
week of subtle work this UI should not own, and Radix provides it behind a small
interface. Tailwind keeps the light/dark palette in one place (one CSS-variable
block, redefined under `prefers-color-scheme: dark`) and makes "no layout shift
on refresh" a property of the layout rather than of a cascade. TanStack Router's
typed params and links are what make `row click → /d/$name` safe to write once;
`react-router-dom` was a peer, but one typed router is enough.

**Cost.** Dependency count. The frontend now pulls Tailwind and
`@tailwindcss/vite`, TanStack Router, several `@radix-ui/react-*` packages, and
`tailwind-merge`/`clsx`/`class-variance-authority`, plus `lucide-react` for
icons. This is the opposite of the daemon's one-dependency posture, and it is
accepted deliberately: the daemon's dependency surface is a security property
because it holds an auth key and shells out to `systemctl`; the frontend holds
nothing and runs in a browser. It is still kept small — hand-written components
rather than the whole shadcn registry, and no data-table, form, or date library.

**Not changed.** The build/embed constraint stands: `go build ./...` and
`go test ./...` still work with no Node installed, via the committed placeholder
in `internal/web/dist` and the `!dev`/`dev` split. The frontend build remains a
prerequisite for shipping, never for compiling or testing the backend.

**Partly superseded** by the two entries below: the components are no longer
hand-written over Radix, and `clsx` + `tailwind-merge` are replaced by `cn`.
The route, styling, and build decisions here stand.

---

## The UI primitives are shadcn's base-nova flavor over Base UI, with `cn`

**Decision.** The `web/src/components/ui` primitives are the shadcn v4
**base-nova** registry flavor (Base UI, `@base-ui/react`), generated by the
shadcn CLI rather than hand-written. `web/components.json` records the flavor
(`"style": "base-nova"`); a component is added with
`npx shadcn@latest add <name> -y -o` from `web/`, which rewrites the registry's
internal imports (`@/registry/base-nova/ui/x` → `@/components/ui/x`,
`IconPlaceholder` → a real `lucide-react` icon) itself. Class merging is the
`cn` package, re-exported at `@/lib/utils`; `clsx`, `tailwind-merge`, and every
`@radix-ui/*` package are removed. `shadcn` is a **devDependency** (only its
`tailwind.css` is needed at build time, and Vite inlines it). The `@/*` →
`./src/*` alias lives in `tsconfig.json`'s `paths` (without `baseUrl`, which
TypeScript 7 removed) and in `vite.config.ts`'s `resolve.alias`.

**Why Base UI.** It is the primitives layer the current shadcn flavor targets,
so the registry's components work as published and the project stops maintaining a
hand-copied subset that drifts from the registry. Base UI has no `asChild`; a
component that has to render another element takes its `render` prop, which is
a smaller API — one prop rather than a `Slot` dependency and a `Comp`
indirection at every call site. A link that should only *look* like a button is
the one case that must not use it: Base UI's Button always applies
`role="button"`, which would take the link role away from the anchor, so that
anchor carries `buttonVariants()` instead. `cn` is the same clsx +
tailwind-merge behaviour behind one dependency, in a frontend whose dependency
count is deliberately kept small.

**Cost.** Every `<Button asChild>` / `<Badge asChild>` in app code went away,
and the links that looked like buttons — the Deployments screen's two, the 404
and load-failure back links, and the URL field's Open — are now anchors carrying
`buttonVariants()` rather than Buttons. `SidebarMenuButton` renders its link
through `render` instead. A Base UI `Select` also takes `null`, not `""`, for
an unselected value. The registry's components are the registry's, not ours, so
a visual tweak is a diff against the generated file rather than a rewrite of a
component we own — the hand-written palette and the layout above the components
are unchanged.

**Not changed.** The subset is still the app's components only; no form and no
data-table is pulled in (`sidebar` and `toast` are the two registry components
added since, each with its own entry). `go build ./...` and `go test ./...`
still need no Node.

---

## Dark mode stays on `prefers-color-scheme`; there is no `.dark` class

**Decision.** shadcn v4's CLI writes `@custom-variant dark (&:is(.dark *))`
into `src/styles.css` and a `.dark { … }` block beside it. We keep neither. Dark
is the `@media (prefers-color-scheme: dark)` block already in the file, and
Tailwind's built-in `dark:` variant already means `prefers-color-scheme: dark`.
We do keep `@import "shadcn/tailwind.css"` (the `data-open`, `data-checked`, …
custom variants every base-nova component is built on) and the sidebar/chart
variables and their `@theme inline` mappings, including their dark values.

**Why.** The daemon's own node has no theme control — there is no toggle to add
the `.dark` class, and [06-ui.md](06-ui.md) makes the OS the only signal. Left
in, the `@custom-variant dark (&:is(.dark *))` line would break every `dark:`
utility in the generated components, because no ancestor ever gets `.dark`: the
components would render their light branch on a dark page. Removing the variant
makes `dark:` mean the OS again, which is what the palette in this file assumes.

**Cost.** Nothing about the palette changed. A future in-app theme toggle would
be a design change recorded here first, not a class added to a document element.

---

## The navigation shell is shadcn's Sidebar

**Decision.** The top header and its inline nav are gone. The shell is now
`Sidebar` from the same base-nova registry, added with
`npx shadcn@latest add sidebar -y -o`, which also brought its dependencies
(`sheet`, `tooltip`, `separator`, `skeleton`, `use-mobile`). `App.tsx` renders
`TooltipProvider` → `SidebarProvider` → `Sidebar collapsible="icon"` →
`SidebarInset`. The destinations — `/` "Deployments" and `/projects`
"Projects" with one `SidebarMenuSubButton` per project beneath it — are
`SidebarMenuButton`s in a `SidebarGroup` inside `SidebarContent`, and the
sidebar has no header above them. (The project sub-entries, the project screen
they open, the search and filter on the deployments screen, and the current
order and paths came later; see "Projects are listed in the sidebar, and a
project is its own screen", "Client-side search and filtering with fuse.js",
and "Deployments is the home route" below.) The `/api/me` identity and the collapse control share the `SidebarFooter`,
trigger last. The active state comes from the router (`useMatchRoute`: exact by
default on the fixed entries, and `fuzzy` with the project's own params on each
project entry, which stays lit across its screen and its editor) and the anchor
is the button's `render={<Link … />}` — Base UI's `render`, not Radix's
`asChild`.

**Why.** Two destinations in a header was already cramped, and on a narrow
viewport those links competed with the identity for the same row. The registry
sidebar replaces that with one accessible, responsive frame: icon-only collapse
with tooltips keeps every destination reachable without opening the mobile
Sheet, the Sheet is the same component tree at a small width rather than a second
navigation to maintain, and routing uses `render` rather than nesting an `<a>` in
a `<button>`. It is the registry's component, added by the CLI, consistent with
the base-nova decision above.

**What happened to the header.** The old `sticky` header with the wordmark, the
two links, and the identity was removed, and the sidebar has no header either:
the destinations are the first thing in it, which is why nothing above them
competes for attention. The collapse control sits at the foot of the sidebar, so
it reads as belonging to the navigation rather than to the page.

That leaves one case the footer cannot cover: on a narrow viewport the sidebar
*is* a `Sheet`, and a control inside it cannot open it. So the inset's app bar is
`md:hidden` and carries a `SidebarTrigger` (and the wordmark) for exactly that
case. On a wide viewport there is no app bar at all, and the page starts at the
top. The page content keeps its `max-w-6xl` container.

**Cookie-persisted collapsed state.** `SidebarProvider` writes the open/collapsed
choice to a `sidebar_state` cookie on every toggle but never reads it back — it
is written for an SSR caller this client-only SPA does not have. `AppLayout`
reads it in `initialSidebarOpen`, so the choice survives a reload.

**No theme toggle.** Unchanged: dark mode is still `prefers-color-scheme` (see
the entry above), and the sidebar adds no `.dark` class and no toggle. There is
also no user menu or settings page, because the only identity the app has is the
node's, and inventing a second-grant surface would imply authentication that the
tailnet ACL does not provide.

**Not changed.** One `useDeploymentEvents` subscription still lives in
`AppLayout`, above every route; the page content keeps the same readable
`max-w-6xl` container; and `go build ./...` / `go test ./...` still need no Node,
because the sidebar is frontend-only.

---

## Projects are listed in the sidebar, and a project is its own screen

**Decision.** The sidebar's fixed items are **All deployments** (`/`),
**Projects** (`/projects`) with one entry per project beneath it and an **Add
project** entry at the foot of that list (which links to `/projects/new`), and
**New deployment** (`/new`). A project entry opens `/projects/$name`, a
project's own screen: its title, its deployments, and a **Configure** secondary
button on the right that leads to the editor. The editor moved from
`/projects/$name` to `/projects/$name/edit`. The order of the fixed items
changed later, and the **New deployment** entry was dropped — see "Deployments
is the home route" below.

**Why.** The flat three-link nav made a project reachable only through the
Projects list, and the list's only action was Edit, so "look at this project"
and "change this project" were the same screen. The object a user returns to is
a project — to see what is deployed from it — so it belongs in the nav: one
click to a project's deployments. Splitting the project from its editor gives
the project a screen that is a list, and puts the write surface behind a
deliberate **Configure**.

**Where the project list comes from.** `useProjects()` — the same
`/api/projects` query the create form's picker already used — read once in
`AppLayout` and sorted alphabetically, so a poll cannot reorder a row under the
pointer. There is no second source and no second request for the sidebar.

**The project screen is the deployments screen, cut the other way.** The card,
grid, and skeleton are one module (`components/DeploymentCards.tsx`) shared by
`/` and `/projects/$name`; the project screen filters the polled list to one
project. That it filters on the client is what lets a deployment outlive its
project — the API deliberately does not consult deployments on delete — and
still be visible and openable.

**Cost.** The sidebar now depends on a query: while it loads, or if it fails,
the Projects entry simply has no children (the Projects list page still shows
the error and a Retry). A long project name truncates in the sidebar. `/projects/new`
still shadows a project named `new`, now for both screens; that is unchanged.

---

## Deployments is the home route; the project list moves back to `/projects`

**Decision.** `/` renders the deployments list, now labelled **Deployments**,
and the project list lives at `/projects`. The sidebar order follows:
**Deployments** first, then **Projects** (with its per-project entries and **Add
project**). The **New deployment** sidebar entry is gone; the Deployments
screen's own primary button, which carries a plus, is the way in. `/deployments`
is no longer a screen — it redirects to `/`, because the URL was live and should
not 404.

**Why.** This reverses the projects-as-home decision above: the deployments
list is what an operator opens the UI to watch, so it is the landing screen
again, and a project is one click away in the sidebar. Renaming it from "All
deployments" to "Deployments" drops the word that only existed to contrast it
with a project's own deployments screen. Removing the **New deployment** nav
entry leaves a single, contextual way to create one — the button on the screen
whose subject is deployments — rather than a third fixed destination that
duplicated it.

**Cost.** One extra route, the `/deployments` redirect. Every link that meant
"the deployments list" points at `/`; every "back to projects" link points at
`/projects`. The Deployments entry's `isActive` is an exact match on `/`, so it
does not light on `/d/$name`; each project entry still opts into `fuzzy`.

---

## The create-deployment form is a modal, not a route

**Decision.** The **New deployment** form is a dialog
(`components/NewDeploymentDialog.tsx`), opened by the Deployments screen's own
primary button and by a project screen's empty-state button (which passes the
project to preselect). `/new` is no longer a screen; it redirects to `/`. The
project create form stays a route (`/projects/new`), because it is reached from
the Projects list and is an ordinary destination.

**Why.** Creating a deployment is a step taken *from* the deployments list — the
screen whose subject is deployments — not a place to navigate away to. As a
modal it keeps the list in view behind it, the new row appears there when the
dialog closes, and the form no longer needs a URL, a search parameter, or a
route to carry the preselected project: a prop does. The sidebar's **New
deployment** entry was already removed in favor of the button, so nothing was
left that wanted a route.

**Cost.** The Deployments and project screens each own an `open` piece of state
and render the dialog. Base UI unmounts the popup when it closes, which is what
makes every open start from a clean form. `/new` redirects to `/` so the URL
that was live still lands somewhere. The dialog is wider than the registry's
default (`sm:max-w-2xl`) and scrolls within `max-h-[85vh]`, because the form is
long.

---

## Client-side search and filtering with fuse.js

**Decision.** The deployments screen filters by project with a `Select` on the
**left** of the search box, and searches by deployment `name` or `ref` (the
branch) with **`fuse.js`** (`ignoreLocation: true`), both over the polled
`/api/deployments` list. `/new` accepts a `?project=` search parameter, the
form's only one, which preselects the project.

**Why client-side.** `/api/deployments` is small and already fetched whole and
polled; a server-side query would be a new API contract and a second source of
truth for the same rows. Filtering first and searching the remainder is what
makes the two compose without a shared query language.

**Why fuse.js rather than hand-rolled.** A subsequence matcher is twenty lines
and a bad one: it has no scoring, no typo tolerance, and no multi-key search, and
the branch names it has to match are long. fuse.js is small, has no peer
dependencies, and is the one frontend runtime dependency that is neither from
the shadcn registry nor TanStack. Recorded here because the frontend's small
dependency surface is itself the decision — see the "Stack" section of
[06-ui.md](06-ui.md).

**The project filter offers only projects that have deployments**, so it cannot
select something that would only empty the list, and uses Base UI's null value
for "All projects", which cannot collide with a project literally named `all`.
A search that matches nothing says so and offers **Clear filters**, rather than
showing the first-run empty state, which means "no deployments at all".

**Cost.** Roughly ten kilobytes gzipped in the bundle; nothing in the Go build
or test path is touched.

---

## Confirmation toasts are Base UI's Toast, above the router

**Decision.** A user-initiated action that succeeds raises a toast: create a
deployment, redeploy, restart, resume, stop, and delete. The component is the
base-nova registry's `toast` (`npx shadcn@latest add toast -y -o` from `web/`),
which is Base UI's Toast (`@base-ui/react/toast`) and ships a module-level
`toast` manager plus a `Toaster` that renders the provider, portal, and
viewport. One `Toaster` is rendered in `main.tsx`, inside the
`QueryClientProvider` and **above** `RouterProvider`. Toasts are success-only.

**Why Base UI's Toast rather than sonner.** base-nova ships the Base UI one, so
it comes from the same registry and the same primitives layer as every other
component, is added by the CLI with its imports rewritten, and adds no
dependency. sonner would be a second toast library and a second styling system
beside the registry's, for the same behaviour.

**Why above the router.** Create navigates to the new deployment's detail screen
on success and delete navigates back to the list. A `Toaster` inside a route would
unmount with that route mid-toast; mounting it once above `RouterProvider`
means the confirmation outlives the navigation that raises it.

**Why success-only, with two exceptions.** A toast confirms something the user
did, so it belongs to a user action and to success; a load, a poll, and an SSE
event raise nothing. Two things deliberately do *not* get a toast, and are
recorded in [06-ui.md](06-ui.md) so they are not "fixed" later: a failure
already renders a destructive `Alert` that persists and carries the server's
message (a toast would say less and vanish sooner), and the URL field's Copy
button already flips its own label to "Copied" in place (a toast restating it
at the same moment is noise).

**Cost.** One more registry component and one more root-level provider. The
frontend dependency count is unchanged — Base UI was already the primitives
layer — and nothing in the Go build or test path is touched.

---

## systemd is the supervisor

**Decision.** Every deployment is systemd user units. The daemon starts and
controls them (transient `systemd-run` units) and otherwise stays out of the
process business.

**Why.** Measured: cgroup limits enforced in the kernel's own files, journald
for logs with rotation and tailing, `Restart=on-failure` restarting a failing
process every second, and lifetimes independent of the daemon. That is the
largest single chunk of code the design would otherwise contain, and it is the
part most likely to be subtly wrong.

**Cost.** Linux only, and `Linger=yes` becomes a prerequisite the daemon must
verify rather than assume.

**Revisit if** a non-systemd target ever matters. The `internal/units` interface
is the seam.

---

## No containers

**Decision.** Isolation is a plain process with cgroup limits. No image, no
runtime.

**Why.** No container runtime is installed and none will be. A container would
also have to bind-mount the checkout, which the process runtime already
requires, so it buys less than it appears to.

**Cost.** A project whose build genuinely needs an image cannot be deployed.
If that becomes necessary it is a new kind, not a change to this one.

---

## One node per deployment, as a unit, not a library

**Decision.** Each deployment gets its own `tssp` process in its own systemd
unit. No many-nodes-in-one-process, no linked library.

**Why.** The library was only needed for two things: many nodes in one process,
and swapping a handler under a stable node. Both were consequences of the daemon
owning the nodes. With systemd owning the processes, one node per process is
exactly the shape `tssp`'s CLI already has, and the second need disappears
because the port block is stable.

**Cost.** One process and roughly 31–51 MB per deployment. At tens of
deployments that is nothing. The real ceiling — every node being a peer in every
device's netmap — is per-node and would not be improved by the change.

**Bonus.** The daemon has no tsnet dependency, and the reconciler is testable by
faking `systemctl` rather than by mocking a node layer.

**Revisit if** there is no systemd, or `journalctl --user` is unavailable, or
the unit count genuinely hurts. Before adopting a library, consider the smaller
change: a `--status-file` flag in `tssp` that writes the URL and applied tags as
JSON, removing the journal parse.

---

## The node is never restarted by a rebuild

**Decision.** The port block is allocated once per deployment and reused by
every release. A rebuild restarts the application only.

**Why.** This is what keeps URLs stable. If the port moved between releases, the
node would have to be re-pointed, and re-pointing means restarting it, which
re-registers the node and risks the URL.

**Cost.** Blue/green swaps need a second port block. v1 uses stop-then-start and
accepts a few seconds of 502 on a URL nobody is watching.

---

## Poll; do not build a webhook receiver

**Decision.** Tracked refs are checked with `git ls-remote` on an interval.

**Why.** A tailnet-only host cannot receive an inbound webhook at all, so
polling is the only mechanism that works everywhere. It also makes a missed
notification cost nothing, and it fits the reconciler model: converge from what
is true, do not depend on an event arriving.

---

## Three kinds, derived from the effective build/run

**Superseded by "v1 has one deployment kind" below; kept as the record of the
earlier decision.**

**Decision.** `process`, `static`, and `external`, derived from which keys are
set rather than declared. The effective build/run is the create request's,
falling back to the project's configured defaults; the port case is a create
request field. See "One creation request; the record carries build and run"
below.

**Why.** The rule underneath is that a deployment is just a local port. Three
derived kinds express every case with no mode field to keep consistent, and an
ambiguous input is an error rather than a guess.

---

## v1 has one deployment kind

**Decision.** There is no `kind` field. A deployment is a process on an
allocated local port: a create request must resolve to a non-empty
`run.command`, and nothing else is accepted. `static` and `external`, and the
`build.output`/`port` derivation that distinguished them, are removed from the
config, the record, the wire type, and the code.

**Why.** A deployment's only job is to be a local port, and every deployment
above the port is identical. The three-kind layer was speculative surface: no
`static` or `external` deployment ever existed, the derivation rules made a
human reason about "is this `static` or `external`?", and the field was carried
through the store, the API, and the UI for no behaviour it bought. The simplest
thing that works is one kind, named by the one thing it must have — a command
to start.

**Cost.** A project that wants the daemon to serve a directory, or that
already runs its own listener to be adopted, is not deployable. That is the
correct v1 boundary; if either becomes a real need it starts here, as a new
decision and a real requirement, not as a kept stub.

**Removed.** `config.Kind`, `DeriveKind`, and `Project.Kind`; `units.Kind*`;
`store.Deployment.Kind` and the `kind` JSON field; the UI badge;
`deploy.ErrNoKind`/`ErrNotProcess` (a request with no `run.command` is still a
`422`, now `ErrNoCommand`); `reconcile.ErrNotImplemented` and its kind guards;
and `spec.Build.Output` with `build.Result.OutputDir`.

---

## `run.command` is an argv array, not a shell string

**Decision.** Config specifies argv. `${PORT0}`, `${DATA}`, `${PUBLIC_URL}` and
friends are expanded when the unit is generated, producing a literal `ExecStart`.

**Why.** No shell sits between systemd and the application, so signals and exit
status are correct and the process tree is one deep. `systemctl show` displays
exactly what runs.

**Cost.** A project needing shell features must say `["/bin/sh", "-c", "..."]`
and accept the shell.

---

## Secrets live in files referenced by `EnvironmentFile=`

**Decision.** No secret value ever appears in config, in a unit file, or in
`ExecStart`. Config names a `0600` file; systemd reads it.

**Why.** Anything substituted into `ExecStart` is visible to `systemctl show`
and to every user on the box. Anything in a unit file is visible in the same
places. `EnvironmentFile=` is the one path that is not.

---

## Transient units for previews, persistent for services

**Superseded by "Reboot: an enabled daemon recovers; deployments are not
persistent unit files"** for the reboot mechanism: non-temporary deployments
are recovered by the daemon at boot through the same `up` path, not by their own
enabled unit files. A temporary unit is still transient. Kept as the record of
the earlier decision.

**Decision.** Previews are `systemd-run` units that vanish on reboot. Services
are unit files, enabled. v1 builds only the transient half: every deployment is
a preview, and persistent services are a Phase 6 task, not built.

**Why.** A preview that does not outlive a reboot is correct behaviour, and it
turns cleanup into a property of the system rather than a background job.

---

## The tailnet ACL is the authentication

**Decision.** No tokens, sessions, or users in the daemon. Reachability is an
ACL on the node's tag.

**Why.** It removes an entire subsystem and makes the access model the same as
everything else on the tailnet.

**Cost.** Anyone the ACL lets reach the node can use the UI, and behind a shared
node one grant covers everything behind it. The README must say this plainly
rather than implying otherwise.

---

## Never take down what works

**Decision.** A failed build leaves the running release alone. A failed start
marks the deployment failed rather than retrying into a bad state.

**Why.** The user's complaint about a deploy tool is almost never "it failed";
it is "it failed and took the working thing with it."

---

## Out of scope: build caching

**Decision.** Build once per commit. No caching, no incremental-build work, no
build-time optimisation.

**Why.** A build takes about 160s warm and 277s cold on an eight-core box, which
is the dominant cost in the loop, but optimising it is a different project with
different tradeoffs. Recorded here so it is not quietly attempted.

---

## Phase 1 is CLI-direct: no daemon yet

**Decision.** `taildeploy up|down|ls|build` orchestrate directly. There is no
`serve` daemon and no HTTP API in Phase 1.

**Why.** The exit criterion is a deployment coming up from a CLI. The API is an
interface over the same code path, not a prerequisite for it. URL stability does
not need a daemon: the name is deterministic, the port block is persisted, and
the node's state directory persists, so restarting the tool leaves the node and
its URL alone.

**Revisit** when the API lands. The seam is `internal/reconcile`.

---

## `down` stops; it does not delete

**Decision.** `down <name>` stops the app and node units and writes `stopped`,
keeping the record, the port block, and the node state directory.

**Why.** Keeping the state is what makes a later `up` reuse the same port block
and the same URL. It also mirrors the API's split between `stop` and `DELETE`.

---

## Orchestration lives in internal/reconcile

**Decision.** The "make this deployment live" path is one function in
`internal/reconcile`, called by the CLI now and by the API and the poll loop
later.

**Why.** Creation, redeploy, and crash recovery must not drift into three
implementations, and this is the seam that lets the whole path be tested with
fakes for systemd and the tailnet.

---

## Fetch one ref, shallow; no mirror

**Decision.** `internal/git` keeps no local repository. `Resolve` is a plain
`git ls-remote` against the URL and returns both the commit and the exact
remote ref name it matched; a build then materializes its commit with
`git init` + `git fetch --depth=1 <url> <matched-ref>` + `git checkout --detach
FETCH_HEAD` into `<builds>/<project>/<commit>/src`, reading the commit back with
`git rev-parse HEAD` and recording that as what was built. The shared bare
mirror at `<state_dir>/mirrors/<name>.git` and the `git archive` export are
gone, and no function creates a bare repository.

**Why.** The mirror existed for one reason: to give a build a local object
store to export a commit from without racing a moving remote ref. A depth-1
fetch of a single ref does that job directly, and the poll loop already
resolved one ref against the remote to decide whether to build at all. The
mirror's cost was real and unbounded: an `EnsureMirror` fetched *every* branch
and tag of the repository, so opening the create form (`GET
/projects/{project}/refs`) pulled a full ref set for a repository with thousands of
branches, and the daemon kept a copy of every one of them on disk. Removing the
mirror also removes per-project local state entirely, so a misconfigured or
attacker-supplied URL can no longer cause an unbounded clone to be kept.

**Cost.** Each deployment fetches its own branch tip rather than sharing one
mirror fetch across deployments of the same project. Releases are still shared per
project+commit (the `.built` marker and the release directory are keyed by commit),
so the common case — many deployments of one project at the same commit — still
checks out and builds once. A ref that moves between `Resolve` and the fetch
makes the release directory key and the recorded commit disagree; the record
wins and reports what was actually fetched, and the next poll converges on it.

**Not changed.** Ref resolution is still exact (a branch beats a same-named tag;
a fully qualified `refs/...` is matched verbatim), the `.built` marker is still
the only evidence a release is usable, and the work tree keeps its `.git` so an
application that runs `git rev-parse --show-toplevel` finds its own source root.

---

## A `process` release is the kept checkout

**Decision.** The build runs in `<state_dir>/builds/<project>/<commit>/src` and that
directory is the release; `WorkingDirectory=` points at it.

**Why.** The example config builds a binary to a relative path and runs it by a
relative path. Keeping the checkout makes that work with no copy step, and the
`.built` marker — not the directory's existence — is what says a release is
complete.

---

## The release root is a placeholder, and a relative first argument is refused

**Decision.** `run.command` gains two placeholders: `${RELEASE}` is the release
root (`<builds>/<project>/<commit>`, the parent of the checkout) and `${SRC}` is the
checkout itself (`WorkingDirectory=`). Creation refuses a `run.command[0]` that
contains a `/` and is not absolute, with a `422`.

**Why.** The project documented "build a binary to `../kv`, then run `../kv`",
and it cannot work: systemd resolves `ExecStart`'s first token as an absolute
path or a bare name on `PATH`, never against `WorkingDirectory`. A real
deployment failed with `Failed to find executable ../devcontrol: No such file or
directory` after a build that had in fact written `<release>/devcontrol`. The
build's `-o ../x` already lands in the release root, so naming it needed a
placeholder, not a copy step: `${RELEASE}/devcontrol`. The relative form is
refused at creation rather than left to fail at start, because that failure
lands after a multi-minute build and reads as a build problem when it is a unit
problem.

**Cost.** A command that happened to work under another process manager is
rejected, and an operator who wants a path relative to the checkout must write
`${SRC}/x` or an explicit `["/bin/sh","-c","..."]`. A bare name and an absolute
path are unchanged.

**Not changed.** A record is never re-validated on read: a deployment created
before the rule keeps its command and keeps working.

---

## Declared env for non-secrets; the file for secrets

**Decision.** `run.env` — a map of `NAME: value` in `spec.Run`, declarable in a
project's `projects.json` `run` block or in a create request — is passed to the
application unit as `systemd-run --setenv=NAME=value` arguments. The
per-deployment env file at `<state_dir>/deployments/<name>/env` and its
`EnvironmentFile=-` stay exactly as they are, and still win at runtime.

**Why.** The only way to set an environment variable was the per-deployment
file, which nothing creates: it was hand-written during a deployment and is
removed with the deployment's directory on delete. Non-secret configuration —
an environment name, a log level — belongs in config, where it is reviewable and
survives a delete/recreate. Secrets do not: they must not appear in a unit file,
in `systemctl show`, or in an API response, so they keep the file.

**Precedence.** The process-derived environment (`PORTn`/`PORT`/`DATA`/
`PUBLIC_URL`/`RELEASE`/`SRC`/`PATH`) is laid down first and a declared value wins
over it; systemd then applies an `EnvironmentFile` after `Environment`, so a
secret still overrides a declared value at runtime. A declared value is also a
`${NAME}` placeholder inside `run.command`.

**Cost.** A declared value is visible in the unit, in `systemctl show`, and in
the API's deployment record — that is the point, and the reason it is not the
route for secrets. systemd is also picky: it rejects non-printable environment
values, so creation refuses a key outside `[A-Za-z_][A-Za-z0-9_]*` or a value
with a control character with a `422`.

---

## The application unit inherits the daemon's PATH

**Decision.** `PATH` is exported into the application unit from the daemon's own
environment.

**Why.** The systemd user manager starts a unit with a minimal `PATH`. An
application whose `run.command` is `node`, `npm`, or a toolchain under a home
directory would resolve different binaries from its build, or none at all. An
`EnvironmentFile` can override it.

---

## Previews are ephemeral nodes

**Decision.** The node unit is always started with an explicit `--ephemeral` or
`--ephemeral=false`. A preview gets `--ephemeral`; a deployment created with
`ephemeral` false gets `--ephemeral=false`.

**Why.** A node control reaps when it goes offline is the correct lifetime for a
preview, and it turns cleanup into a property of the system. It is passed in
both directions because tssp defaults `--ephemeral` to **true**: omitting the
flag for a persistent deployment silently made it ephemeral, the opposite of
what was asked for. Persistent services are a later phase and will pass it
false.

---

## Readiness is a TCP accept unless a health path is set

**Decision.** `units.ProbeWhile` connects to `127.0.0.1:PORT0`, or does an HTTP GET of
`run.health` when it is set, accepting any 2xx or 3xx.

**Why.** Most applications accept a connection well before they would answer a
health check, so requiring a health path would make it mandatory for every project.

---

## Async creation: `201` before the build, via a per-name job runner

**Decision.** `POST /api/deployments` writes a `building` record and answers
`201` before the build starts. `reconcile.Up` stays synchronous; `internal/jobs`
runs it in a goroutine, serializing per deployment name.

**Why.** A build takes minutes and is triggered by a button; blocking on it is
the wrong shape (docs/05-api.md). Keeping `Up` synchronous preserves the one
"make it live" path and its testability. The runner is deliberately smaller than
Phase 3's reconciler: it serializes FIFO with no queue, because the API `409`s on
a conflicting in-flight state (`building`) before it ever enqueues. Phase 3's
"a newer commit supersedes a queued older one" slots into this per-name seam.

---

## SSE events are a best-effort notification; the store is the truth

**Decision.** One fan-out hub (`internal/events`) publishes every state
transition; `Publish` never blocks and a subscriber whose buffer fills is
dropped. The contract is that a client misses events and still converges by
refetching `/api/deployments`.

**Why.** A blocked publisher would let one slow client stall every deployment's
progress; a dropped subscriber costs nothing because the wire contract already
says events are a notification, not the truth. `reconcile` publishes through a
plain `OnTransition` callback so it never learns the hub exists.

---

## The daemon is itself a node, through the same node path

**Decision.** `taildeploy serve` starts one node fronting its own loopback
`listen`/`http_port`, using `internal/nodes` and `internal/units` exactly as a
deployment does (`ui_name` as hostname, state dir `nodes/ui`, stable URL). On
shutdown it drains HTTP and stops its own node; deployments run on.

**Why.** The one rule — a deployment is a local port fronted by a node — applies
to the daemon too, so there must not be a second node mechanism. Reusing the
phase-1 seam also inherits the journal-scoped URL read and the tag check for
free. `ui` is reserved so the daemon's `taildeploy-ui-node` unit cannot collide
with a deployment.

---

## Build output is a file; app output is scoped journald

**Decision.** `stream=build` tails `<builds>/<project>/<commit>/build.log`, written
by `reconcile` through the existing `build.Spec.Log` writer. `stream=app` reads
journald scoped to the unit's `_SYSTEMD_INVOCATION_ID`, never widened. The log
paths take no store lock and no job slot.

**Why.** Builds are not systemd units, so they have no journal; a file is the
honest source for "why did the build fail". The application is supervised, so
journald is its source — and the invocation scope is what stops a restarted unit
from replaying history. Keeping the log path lock-free is docs/07 invariant 6: a
`Stop` waiting on process output can never deadlock behind a log reader.

---

## DELETE removes the record, the block, and the node state — locally honest

**Decision.** `DELETE /api/deployments/{name}` stops the units, deletes the
record, releases the port block, removes `<state>/nodes/<name>`, and publishes
`removed`. It deliberately does **not** remove builds (shared, keyed by
project and commit).

**Why.** With the record, block, and node state gone, a later create of the same
name is a fresh deployment with a fresh URL — locally honest deletion. What it
cannot do is force Tailscale to release the node name immediately; that reaping
(roughly an hour) remains the Phase 6 "honest deletion" task.

---

## Host config in TOML; projects in projects.json

**Decision.** `taildeploy.toml` is host and operator configuration only:
`state_dir`, `listen`, `ui_name`, `auth_key_file`, `tag`, `identity`,
`poll_interval`, the unit limits, and `[defaults.build]`/`[defaults.run]`. The
project list — name, clone URL, and optional per-project build/run overrides —
moves to `<state_dir>/projects.json`, a daemon-owned JSON file written atomically
(temp file + rename) under a process mutex and an advisory lockfile, with
`taildeploy project add|ls|rm` as its CLI (`internal/projects`, reusing
`internal/lockfile`). A create request keeps its exact shape; the daemon
resolves `project` against `projects.json`, layers the request's build/run over the
project's overrides over the host defaults, and persists the **project URL** and the
effective scripts in the deployment record. `config.Load` now rejects unknown
keys, naming the key, so a leftover `[[project]]` or `output = ...` fails loudly.

**Why.** The project list is mutable while the daemon runs — adding a project should
not require editing a file the daemon is holding and restarting it — and it is
written by a different actor than the host settings. Keeping it in the config
meant the daemon owned a TOML file it could not safely rewrite and a create
could only use a project that was in the file at startup. Splitting the two gives
the list a small atomic JSON store and a CLI, and makes the config a file only
the operator edits by hand. Persisting the project URL is what lets a deployment
keep working after its project is removed from `projects.json`: a redeploy, a poll
converge, and recovery all read the record, not the project list.

**Cost.** Two files to know about in place of one. `project add` sets only name and
url; per-project build/run overrides are edited in the JSON. A record written
before this change carries no `repo_url` and falls back to `projects.json` for its
project; a record whose project is gone from `projects.json` and has no URL cannot be
re-driven and is honestly recorded stopped.

**Supersedes** the `[[project]]` allowlist in the config described by "One
creation request; the record carries build and run" and in
[04-config.md](04-config.md).

---

## Projects are managed over the API, not only the CLI and the file

**Decision.** The daemon gains a write surface for `<state_dir>/projects.json`:
`POST /api/projects`, `GET /api/projects/{project}`, `PUT /api/projects/{project}`, and
`DELETE /api/projects/{project}`, alongside the existing `GET /api/projects` (names) and
`GET /api/projects/{project}/refs`. `GET /api/projects` keeps its shape — an array of
names — because the create form's picker needs nothing else; the single-entry
read is what a management screen edits. `PUT` is a whole-entry replacement, not
a merge: an omitted `build`/`run` clears that override, so the object a client
read back round-trips. A write validates the entry (name, URL) and its declared
`run` with the create path's rules (`deploy.ValidateRunOverrides`), so a project
that could never produce a runnable deployment is a `422` when it is written
rather than at every create. The store gains `Update` and a `projects.ErrInvalid`
sentinel. The CLI is unchanged: `project add|ls|rm` still exists, and per-project
overrides are no longer only a hand-edit of the JSON.

**Why.** The list is mutable while the daemon runs, and the UI is the surface an
operator is already in. Requiring a shell on the host to add a project, or a
hand-edit of the daemon's own data file to set a build command, leaves the two
common operations outside the interface. The API is the same mutation surface,
under the same tailnet-ACL authorization as every other endpoint, and it writes
through the store's existing atomic, lockfile-serialized path, so the CLI and
the daemon still cannot lose an update.

**Cost.** A second writer of `projects.json`, sharing one store with the CLI. The
list stays names-only, so a management screen makes one request per displayed
entry — acceptable for an operator-curated allowlist, and it leaves the create
picker's contract unchanged. A URL is not fetched on write, so a typo is
accepted and surfaces at the next refs or create rather than at the write.

**Supersedes** the file-and-CLI-only half of "Host config in TOML; projects
in projects.json": that decision's split of host settings from project data stands, as
does its atomic store.

---

## A project, not a repo, is the primitive

**Decision.** The top-level, operator-managed primitive is a **project**: a name,
a clone URL (its source), and the overrides that make that source deployable.
`internal/repos` becomes `internal/projects`, `<state_dir>/repos.json` becomes
`projects.json` (array key `projects`), the API serves `/api/projects`, the CLI is
`taildeploy project add|ls|rm`, and a deployment record and a create request name a
`project`. It is deliberately **flat**: one project is one deployable target, and
a monorepo is several projects sharing one source — the URL is not unique, and
nothing dedupes or coordinates between them. A project also carries the
deployment's lifecycle defaults (`ephemeral`, `temporary`, `ttl_days`), layered
request → project → constant. A subdirectory field is **not** added: a target's
directory is expressed in its argv today (`npm --prefix web`,
`["${SRC}/web/run.sh"]`), and a `path` field is deliberately deferred with a
recorded trigger ([11-projects.md](11-projects.md)). The rename is hard: no
`/api/repos` alias, no legacy `repo` read, no `repos.json` fallback.

**Why.** The entries were never repositories: the name is the identity, the URL
is an attribute, and the URL is not unique. Two entries over one URL were already
how a monorepo read, but the vocabulary said "two repositories", which made the
common case look like a mistake. Making the project the primitive and the source
an attribute is what lets "several deployable targets over one source" be the
obvious shape rather than a workaround. Nothing below the port changes: the node,
the port block, the build-then-swap path, and the record as the source of truth
are untouched, which is the architecture's own test that this belongs above the
port.

**Cost.** A state file and an API surface that break with it. There is no
compatibility read: a `repos.json` in the state directory fails startup and every
CLI verb with the one fix (delete the state directory and recreate), and a
deployment record with no `project` is recorded stopped rather than re-driven
into `builds//<commit>`. A silent half-working instance is worse than a loud
reset, and reset is accepted — the state directory is disposable. The
subdirectory gap is real for a target whose app needs a working directory: until
`path` lands, that target wraps its run command in `sh -c`.

**Supersedes** the naming in "Host config in TOML; projects in projects.json":
its split of host settings from project data, and its atomic store, stand. It
extends "One creation request; the record carries build and run" by adding the
lifecycle defaults to the project layer.

---

## One creation request; the record carries build and run

**Decision.** Deployment creation has exactly one receiver,
`deploy.Service.Create`, used by both the HTTP API and the CLI. A request is
`{project, branch?, name?, ephemeral?, build?, run?}`: `project` is required, the
build and start commands are argv arrays that override the project's fallback,
`branch` defaults to the remote's default branch, and `ephemeral`
defaults to true. The effective build, run, and ephemeral are persisted **in the
deployment record**, and the reconciler reads them from the record rather than
from config. The config's `[[service]]` layer — parse-validated and never
materialized — is deleted; `[[project]]` becomes an allowlist whose build/run are
fallbacks (superseded below: the allowlist is now `projects.json`).

**Why.** Three things were tangled: name derivation lived in the API
handler, the CLI orchestrated separately, and the scripts that actually ran came
from config by project name, so a request could not override them and a redeploy
faithfully reproduced the project's config rather than the deployment that was
asked for. Making the record the source of truth for the scripts removes the
drift: create, redeploy, and crash recovery all read the same record.
The `[[service]]` layer was dead code — `cfg.Services` was read by nothing
outside `internal/config` — so deleting it removes a second, unused notion of a
declared deployment.

**Defaults and naming.** `branch` omitted means the remote's default branch,
resolved with `git ls-remote --symref <url> HEAD` (a bare mirror does not set
`refs/remotes/origin/HEAD`). The derived name is the project slug alone on the
default branch and `<project>-<branch>` otherwise, so the common case has the
short URL. Two projects whose slugs collide on their default branch refuse the
second with a `409`, which is honest.

**Not changed.** `run.command` is still argv; the request's scripts are arrays,
never a shell string. The node is still created once and never touched by a
rebuild. `ephemeral` is a node property only for now; persistent application
units remain the Phase 6 task.

---

## `tracked` means the reconciler follows the ref

**Decision.** A record's `tracked` flag means "the poll loop watches this
deployment's `ref` and rebuilds when it moves". Creation sets it true, because
a create request always resolves to a branch (the default branch when none is
given). The loop reads it first and ignores an untracked record entirely.
Nothing sets it false in v1, where every deployment is a process tracking its
branch.

**Why.** `ref` stopped being a useful signal for "should this be watched" once a
branch became mandatory — every created deployment has one. `tracked` states
the intent directly. It belongs in the record, not the config, because it is the
deployment's nature rather than the project's, and a redeploy or a restart must
reproduce it.

---

## The poll converges `live` and `failed`; `stopped` and in-flight are left alone

**Decision.** The loop polls a record when it is `tracked` and its state is
`live` or `failed`. It never polls `stopped` (a deliberate stop must not be
revived), `building`, or `starting` (an operation is in flight and the per-name
slot owns it). A poll only converges when `git ls-remote` shows the ref has
moved from the record's commit.

**Why.** `live` is a release that should be up, so a moved ref must rebuild it.
`failed` is the same intent after a failed attempt: including it means a fixed
commit is picked up automatically on the next push, which is the point of
tracking a branch, while a manual `stop` stays deliberate. Requiring a real
commit change keeps a permanently-failing build from being retried every
interval — the retry waits for the next push.

---

## Recovery revives only what is meant to be up

**Extended by "Reboot: an enabled daemon recovers..." and "A temporary
deployment expires...": a non-temporary `live` record with an inactive
application unit is started (this is what brings it back after a reboot), while
a temporary `live` with an inactive unit is recorded `stopped` instead, so a
preview never outlives a boot.

**Decision.** On `serve` start, recovery walks every record before the daemon
accepts traffic:

- `stopped` / `failed`: untouched. Terminal states are authoritative
  (docs/07 invariant 2); a restart never revives a deliberate stop or an
  operator-visible failure.
- `live`: if the application unit is active (`systemctl --user is-active`), it
  is left alone; if it is not, it is brought up through the same `up` path,
  reading project/ref/build/run from the record.
- `building` / `starting`: the operation that wrote this state died with the
  previous process. If a release is still active under it, converge to the ref
  (do not guess which commit is running); otherwise write `stopped` and stop the
  leftover units.

A record that carries no clone URL and names a project no longer in `projects.json`
cannot be re-driven and is recorded `stopped`. Recovery and the poll converge
through `up`, which never revives a stopped record, so a stop that lands in the
window between their decision and the converge wins.

**Why.** This is the reading of docs/07 invariant 7 under which both halves do
distinct work on disjoint states: "anything not actually active is marked
stopped" is the in-flight case (a state whose operation is gone), and
"everything that should be running is started" is the `live` case. Relabelling
an active in-flight record `live` would attach it to a commit that may not be
the one running, so it is converged instead of relabelled. Recovery reads the
record, not the config, for the same reason the rest of the reconciler does —
a restart must reproduce the deployment that was asked for.

---

## One per-name slot; a queued converge re-resolves the ref

**Decision.** The poll loop and the API share one `internal/jobs.Runner`: every
create, redeploy, and poll converge for a name goes through the same
per-name slot, so at most one release operation per deployment runs at a time.
The loop keeps at most one converge queued or running per name, and that
converge resolves the ref when it runs, not when it was scheduled. A newer
commit therefore supersedes a queued older one: the queue holds "converge this
deployment", not "build this commit", and there is never a queue of more than
one.

**Why.** docs/07 invariant 3 has two requirements that pull in opposite
directions — serialize, and never build a stale commit that a newer one has
replaced. A FIFO of commits would build every commit in turn; a single pending
commit slot would force the loop to fix the commit at schedule time. Resolving
the ref at run time gives both: the shared slot serializes across the loop and
the API, and the work is idempotent convergence to what is true now, which is
the reconciler's own principle.

---

## A converge never revives a stop; revival is explicit

**Decision.** No automatic path brings a deliberately stopped deployment back:
`Up` — the entry both creation paths dispatch after writing a `building` record
— never leaves a `stopped` record, and neither do `Redeploy`, the poll loop, or
recovery. `deploy.Create` refuses an existing name and `Redeploy` still refuses
a `stopped` record. Revival is a separate, explicit action — `POST
/api/deployments/{name}/resume`, `taildeploy resume <name>`, and the UI's
Resume button — behind one seam:

- `Orchestrator.BeginResume(name)` is the *only* write in the system that may
  leave `stopped`. It atomically moves `stopped → building` inside
  `store.Update`'s mutation, under the process mutex and the store lockfile,
  and refuses anything that is not stopped. It is the explicit user action made
  atomic, so two concurrent resumes cannot both claim the record.
- `Orchestrator.Resume(ctx, name)` is the continuation. It reads project, ref,
  build, and run from the record and calls the same `up` everything else uses,
  so the stored port block, node state directory, and URL are reused and the
  URL does not change. It is not a forced rebuild: a release already built for
  the resolved commit is reused, exactly as a poll would.

`up`'s step-7 guard is left untouched, so a stop that lands after the claim —
or during `Resume` — still wins (docs/07 invariant 2).

**Why not a `revive` flag on `up`.** An earlier revision carried an unreachable
`Orchestrator.Revive` that passed a `reviveStopped` flag into `up`, relaxing the
step-7 guard. That makes every caller of `up` a potential reviver and lets the
invariant survive only as long as each call site passes the right value. A
separate claim keeps `up` unconditional — it can never leave `stopped` — and
reduces revival to one method whose guard is the single place that says
"stopped → building is allowed".

**Why not let `Redeploy` revive.** `Redeploy` already means "rebuild the current
ref and swap the running application"; a stopped deployment has no running
application to swap, so overloading it would make one verb mean two things and
would drop the deliberate conflict that protects a stopped record from a stale
click. A distinct `resume` action is honest in the API, the CLI, and the button
that carries it.

**Cost.** A stopped deployment still keeps its record, port block, and node
state, so resuming reuses its URL — that is the point. Resume is not a rollback:
it converges the tracked branch, so a branch that moved while the deployment was
stopped is rebuilt on the way back. The UI must present resume as the primary
action for a stopped deployment and explain why Redeploy and Restart are
disabled (it does, in their tooltips).

---

## Builds are serialized globally

**Decision.** One build at a time across every deployment, via a mutex in the
Orchestrator that covers the checkout and build but not the swap.

**Why.** docs/07's one-build-at-a-time rule: a push storm that moves many
tracked refs on one poll tick must not saturate the box. The per-name job slot
still lets a converge for one deployment swap while another builds; release-time
concurrency is where the box is at risk, so that is what is bounded.

**Cost.** An API create can wait behind a poll build, and vice versa. That is
the intended bound, and the alternative — unbounded parallel builds — is what
the rule exists to prevent.

---

## A deployment may only bind its own allocated block

**Decision.** After the application answers its readiness probe, the reconciler
reads the TCP ports the unit's processes are listening on and fails the
deployment if any socket is inside **another deployment's** allocated block or
is **outside this deployment's block and outside the kernel's ephemeral
range** (`/proc/sys/net/ipv4/ip_local_port_range`), which nothing could have
allocated. Everything else outside the block — an OS-assigned ephemeral port in
particular — is logged on one line and tolerated. The discovery is
behind the `internal/units` seam (`Manager.Listeners`), reads the unit's
**cgroup** so a helper the application spawned counts, and attributes each
socket by inode so one deployment's listeners are never read as another's (all
units share the host's network namespace, so `/proc/<pid>/net/tcp` alone lists
every deployment's sockets). A failed enumeration is logged and the check is
skipped: a read must never fail a healthy deployment.

The ephemeral range is the discriminator, not a floor. An earlier version of
this check failed on any port below `ports.MinPort`; that is wrong, because
applications legitimately listen on OS-assigned ports well *above* the
allocator's range — devcontrol binds several — and it missed every hardcoded
port above the floor, which is where hardcoded ports actually live (devcontrol's
`31602`, the port that caused the incident this check exists for). Reading the
kernel's own definition of "ports the OS assigns" separates the two cases
correctly.

**Why.** The port block is supposed to be the whole story for a deployment, but
only `-addr`-style flags are templated from the allocation, so an application
that binds a hardcoded listening port collides with another deployment and
nothing says so. On one host, a second `devcontrol` failed with `127.0.0.1:20001
not ready within 30s: connect: connection refused`; the real cause was `listen
tcp 127.0.0.1:31602: bind: address already in use` — its own fixed port, outside
its block, held by another deployment. Asserting at start turns that into a
message that names the offending port, the block, and the unit, at the one
moment the cause is visible.

**Why assert, not trust.** A deployment listening outside its block cannot be
fronted correctly by its node, and the failure otherwise surfaces later as an
unrelated timeout. Failing the swap is the reconciler's own rule (docs/07
invariant 8).

**Why not the strict rule.** "Every listening socket must be inside the block"
is wrong: a healthy `devcontrol` also binds several OS-assigned ephemeral ports
that no flag controls, so the strict rule would fail a correct deployment. Only
the two unambiguously-wrong cases fail, and the rest is visible in the log.

**Cost.** The check runs once, at start, after readiness; a socket opened later
is not re-checked. It reads the unit's cgroup for discovery, and the other
deployments' blocks come from the same `ports.Allocator.Snapshot()` the
allocator writes, so no second source of port truth is introduced.

---

## A preview serves a development build of the panel

**Decision.** A project whose build produces an admin panel may build it in
development mode, so the panel a preview serves is a Vite development build:
`NODE_ENV=development ./tool/pnpm --dir control/adminhttp/panel build`. For
`corp` this is the `before` step of its `projects.json` entry. Vite derives
`import.meta.env.DEV` from `NODE_ENV` (`DEV = !(NODE_ENV === "production")`), so
the built bundle behaves as a local dev instance without running Vite's dev
server.

**Why.** taildeploy exists to test changes and hand out branch previews, so a
preview should behave like the developer's local `devcontrol`, not like
production. Dev-only affordances — the onboarding survey's Skip link,
`serverUrl()` pointing at the deployment's own host instead of
`login.tailscale.com`, dev feature-flag overrides, the debug tooling, Stripe
test keys — are all gated on `import.meta.env.DEV`; without this a preview
silently hid them.

**Why not the Vite dev server.** devcontrol can serve the panel through a live
Vite dev server (`-webdev ""` plus `TS_DEBUG_RUN_JS_DEV_SERVER=1`), which adds
hot reload but is a long-lived per-deployment process serving unbuilt source.
That does not fit "build the commit, serve the artifact" and is heavier for a
preview. A development *build* keeps the artifact model: the deployment is
still one commit, built once.

**Cost.** A preview is not a production bundle — React's development runtime,
dev warnings, an unminified bundle — which is the point, but it means the
preview is not a faithful production smoke test. The mode lives in per-project
`projects.json`, not in code, so it is a convention an operator applies, not
something taildeploy enforces.

## A temporary deployment expires; expiry stops it, never deletes it

**Decision.** A create request may mark a deployment temporary (`temporary:
true`, `ttl_days`, default 7). The record carries `temporary`, `ttl_days`, and
an absolute `expires_at` fixed at creation. The poll loop reaps an expired
temporary deployment by scheduling a stop through the same per-name job slot
every build and API action uses; being behind that slot is deliberate, so a
build or a swap in flight for the name settles before the stop runs.
`StopExpired` re-reads the record and does nothing unless it is still
temporary, still expired, and not already stopped, then takes the ordinary
`down` path: units stopped, state `stopped`, a transition published. Expiry
never deletes the record, the URL, or the port block — it leaves exactly what an
explicit stop leaves. A stopped temporary deployment is brought back by
`Resume` (`POST /api/deployments/{name}/resume`), which reuses the node and its
URL and renews `expires_at` to now + `ttl_days`. A record with no `temporary`
field (everything written before this change) is persistent and keeps working
untouched.

**Why.** A preview that is never reaped is a landmine: it holds a node, a port
block, and a slot in every device's netmap forever. A TTL makes cleanup a
property of the record rather than a human remembering. Stopping rather than
deleting is the point: a preview the user returns to should be one click from
alive again with its URL intact, and the port block and node state are what make
that true. Routing the reaper through the per-name slot is what keeps it from
racing a build: docs/07 invariant 3 already says one release operation per
deployment, and the TTL is just another operation on that deployment.

**Cost.** One more field set on the record and one more poll action. A temporary
deployment's deadline is fixed at creation, so an automatic poll rebuild does
not extend it. A start after the deadline — a resume, or a manual redeploy —
renews the window from `ttl_days`; the automatic paths stop an expired record
instead of starting it. Renewing on a deliberate start is the intent: the user
is choosing to keep it.

**Not this.** Delete-on-expiry. Deleting would discard the URL and the node
identity and make "come back later" impossible.

---

## Reboot: an enabled daemon recovers; deployments are not persistent unit files

**Decision.** Non-temporary deployments come back after a reboot because an
**enabled systemd user unit for the daemon** starts `serve`, whose `Recover`
walks the records and brings every non-temporary deployment that is meant to be
up back through the same `up` path a create uses. Temporary deployments are
transient and are **not** recovered: a temporary `live` whose application unit
is not active after a start is honestly recorded `stopped`. `serve` is installed
as a user unit with `taildeploy service install` (written to
`$XDG_CONFIG_HOME/systemd/user/taildeploy.service`, then `daemon-reload` and
`enable`); `Linger=yes` — already a preflight requirement — makes the user
manager start it at boot. Per-deployment persistent unit files were considered
and rejected.

**Why recovery-driven rather than persistent deployment units.** The startup
order is load-bearing (docs/03): allocate the port, start the node, read its URL
from the journal, start the application with that URL, probe, assert the block.
A persistent application unit started directly by systemd at boot would carry a
`PUBLIC_URL` baked in when the unit was written and could not re-read the node,
re-run the tag check, or assert the port block; it would also be a second source
of truth for "what should run" alongside the record, and an explicit `stop`
would have to `disable` the unit to stay stopped, coupling stop semantics to
unit-file lifecycle. Recovery-driven keeps exactly one "make it live" path and
one source of truth, and it is the reconciler's own principle: converge from
what is true, do not depend on an event (here, a unit start). systemd still
supervises — it starts the daemon and owns the app and node units' restart
policy — it just does not own *which* deployments should be up; the record does.

**Why an explicit stop still wins.** `Recover` revives only a non-terminal,
non-temporary `live` record whose application unit is not active. `stopped` and
`failed` are untouched (docs/07 invariant 2), and a temporary record is stopped,
not started, so a preview never outlives a boot.

**Cost.** If the daemon is not enabled at boot, nothing comes back; that is the
same one-time operator step as `Linger=yes`, made explicit by `taildeploy
service install`. Between boot and the daemon's recovery the deployments are
briefly down; recovery is seconds.

**Supersedes** "Transient units for previews, persistent for services" for the
reboot *mechanism*: services are recovered by the daemon, not by their own
enabled unit files. A temporary unit is still transient.

---

## No host build or run command: a project declares its own scripts

**Decision.** `[defaults.build]` is removed, and `[defaults.run]` carries only
`ports` and `health`. The host has no build or run *command*. A project's `build`
and `run` in `projects.json` are the base for a deployment's scripts, and a
create request may override either. `run.command` is required: the API refuses to
write a project without one (`deploy.ValidateRun`), and the create path refuses a
`422` for an entry added another way. `build` stays optional, with absent meaning
"no build step", because a source that needs no build is a real project.

**Why.** A single host default cannot be right for two projects: an example
`[defaults.build] command = ["npm", "ci"]` would silently become the build for a
Go service. And the old `run.command` requirement was only satisfied when a host
default happened to exist, which made the form's "Left empty, the host default is
used" a promise the host might not keep. The project is the deployable target
([11-projects.md](11-projects.md)), so its build and run belong to it, declared
once and read where it is configured.

**Cost.** A project that relied on the host default now declares its own script,
and `[defaults.build]` / `[defaults.run] command` are startup errors rather than
silently ignored, so a host that still carries them must drop them. `taildeploy
project add <name> <url>` sets no run command, so an entry it adds is stored but
cannot be deployed until a run command is written through the API or the file.
`run.health` stays host-level, because one value can suit every project; the port
count was host-level here too and then became a fixed host block — see "The port
block is a fixed host size, not a per-project count" below.

**Supersedes** "Host config in TOML; projects in projects.json" only in that
`[defaults.*]` no longer carries a command. The file split and the ownership of
each file are unchanged.

---

## The port block is a fixed host size, not a per-project count

**Decision.** Every deployment reserves the same contiguous block of `port_block`
ports (default 16). `run.ports` is gone from `spec.Run`, from a project entry, and
from a create request: a user never states a count.

**Why.** Knowing how many ports an application opens is not a deploy-platform
concept, and it is hard to get right — the wrong number silently under-allocates
and pushes extra listeners outside the block. The count is a property of the
*reservation*, not of the release: the node is pinned to `PORT0` for the
deployment's life, and the rest is headroom for whatever else the application
binds. So the size is one host-wide setting — the operator picks a number that
fits the largest application on the host — and `PORT0`…`PORTn-1` are always
available to the process.

**Cost.** A deployment reserves ports it may not use. At 16 that is ~2,800
deployments in `20000–65535`, far beyond what a tailnet host holds. An application
that genuinely needs more must raise the host setting; the escape hatch is the
operator's, not every user's.

**Never inferred from `run.command`.** Counting `${PORTn}` placeholders would
under-allocate: the `corp` project names only 7 of the 12 ports it uses, because
the rest are opened by the process or a child it spawns. `run.command` is argv,
not a shell string, and a placeholder is expanded *after* allocation, so the argv
cannot be the source of the size.

**Existing blocks are not resized.** `ports.Block` honours the requested size only
on the first allocation and returns an existing block whatever its length.
Rewriting it could move `PORT0`, which is exactly what the stable-URL property
forbids; it is also what lets `port_block` change without disturbing live
deployments.

**Related.** It narrows "The node is never restarted by a rebuild" from a
per-deployment count to a host constant, and it is the last piece of the port
allocation a project must not carry.

---

## A release is reclaimed by reachability, not by age

**Decision.** A build writes `<state_dir>/builds/<project>/<commit>`, and a
garbage collector (`internal/gc`) deletes one only when it is unreachable: no
deployment record names it and no build is producing it. A release with no
`.built` marker is always collectable — a failed or interrupted build is never
reused — and a complete one is collectable only when nothing refers to it.
There is no age or count policy. The sweep runs once at startup and then every
`gc.interval`, holds the global build lock, and renames a release into
`<state_dir>/trash/` before removing it.

**Why.** Releases are the only unbounded thing taildeploy writes: a monorepo
release is hundreds of megabytes and one is kept per commit ever built. Left
alone they filled the host's root filesystem, and a build died with `no space
left on device`. Age would reap a release an operator still means to use, and a
count would too; reachability is the property that actually matters — a record
exists exactly when a deployment can be started again, so keeping its release
while the record exists makes a resume or a redeploy a restart, not a rebuild.
Reference-only also falls out of the model: there is nothing else a release
could be for.

**Cost.** A record that is never deleted pins its release forever. That is the
point — `Delete` is the operator's way to release one — so a stopped or expired
temporary deployment's release stays until the record is deleted.

**Not changed.** `data/` and `nodes/` are never collected, and a build-before-swap
failure still leaves the running release alone.

---

## The record keeps the release it is pointed at

**Decision.** `store.Deployment` gains `release`: the build-on-disk key
(`<buildsDir>/<project>/<release>`, the same value `${RELEASE}` expands to). It
is set when a build succeeds and preserved when a later build fails. A record
written before the field existed has it empty, and the collector falls back to
`commit`.

**Why.** `commit` is the commit a converge is *trying* to build, not the one
that is running: build-before-swap leaves the previous release up when a new
commit fails to build, and `markFailed` moves `commit` forward to the failing
commit anyway. A collector reading `commit` alone would therefore see the
release that is actually running as unreferenced and delete it. `release` is
what makes the record's account of "what is up" honest across a failed build —
exactly the case that motivated the collector.

**Cost.** One field, and a `setStarting` that must set it. `commit` keeps its
own meaning (the fetched commit), so the UI and the ref-moving check are
unchanged.

---

## A build's scratch is inside the release root

**Decision.** `build.Run` runs the build command with `TMPDIR` and `GOTMPDIR`
set to `<releaseRoot>/.tmp`, and removes that directory when it returns.

**Why.** Go's build tool removes its own `$WORK` on a normal exit, but a build
killed by a daemon restart (SIGKILL) does not run that cleanup: on one host
four orphaned `/tmp/go-build*` directories had accumulated to several gigabytes
and helped fill the root filesystem. Nothing can safely reclaim `/tmp`, because
it is shared; a scratch dir inside the release root is reclaimed with the
release by the collector, and a killed build's leftovers can never outlive
their own release.

**Cost.** A build needs write space under the state directory for its scratch —
the same filesystem the release is on, which is where the built output lands
anyway. `GOCACHE` is deliberately left shared: the go command age-trims it, and
isolating it would double the cache on a host that also builds by hand.

**Not changed.** A build still streams to `build.log` and writes `meta.json`
then `.built` last.

---

## The state tree is not writable by others

**Decision.** Every directory taildeploy creates gets its group- and other-write
bits cleared, whether it just created it or found it already there
(`fsutil.MkdirAll`); the process asks for umask `0022` at startup instead of
inheriting one; and immediately before a build hands its toolchain a `TMPDIR`,
the whole path above that directory is cleared too (`fsutil.SealPath`), up to the
filesystem root. A directory that cannot be cleared fails the build by name.

**Why.** The systemd user manager starts a unit with umask `0002`, so a daemon
installed as a user unit made its own state directories `0775` — and so did
every child it ran: `git clone` creates a destination's leading directories
`0777 &^ umask`, which is how a release root came out group-writable even though
`internal/build` asked for `0755`. That was harmless only for as long as nothing
depended on it. Once a build's scratch directory became the release root's
`.tmp`, the mode is load-bearing: a tool that materializes a cache under
`TMPDIR` — napi-rs, and so every native binding built on it — refuses a path
another account can write, and reports the refusal as a build failure that names
neither the path nor the permission. The incident was `@swc/core` refusing to
load its native binding, which surfaced as the panel's `pnpm` step exiting 1
after eight minutes of fetching.

The walk upward is the half that cannot be left out. The check that tool makes
covers every ancestor, not just the parent, and the directories above a state
directory belong to the operator: the install directory the state dir was
created in, a home directory. A login umask of `002` — a regular user's on
Ubuntu — leaves those `0775` as well, so narrowing the state tree alone is not
enough, and there is nowhere inside the state tree a scratch directory could be
moved to instead.

**Cost.** An operator's own directory above the state tree may be narrowed,
which is a change to something taildeploy did not create. chmod clears the
write-for-others bits and nothing else, so a directory that is already tighter
(`0700`) is left alone and is never widened, and a sticky directory (a shared
`/tmp`) is skipped. A directory owned by another account cannot be narrowed at
all: that build fails naming the directory and the chmod, rather than leaving a
toolchain to report it as an unexplained exit status. A state directory the
daemon's user does not own fails at startup for the same reason.

**Not changed.** Where a build's scratch directory is (the release root) and
what a deployment is (a local port). `TMPDIR` outside the state tree would have
had the same effect on this failure but would have restored the `/tmp` leak the
scratch directory exists to prevent.

---

## A build runs with -trimpath

**Decision.** Every build step runs with `-trimpath` in `GOFLAGS` — appended to
whatever the daemon inherited, never replacing it — so the objects a build
produces do not depend on where the commit was checked out.

**Why.** A release is a checkout at `<buildsDir>/<project>/<commit>/src`, so
every commit is built at its own absolute path. That is the release model, not an
accident. The go command bakes the source path into the object it produces,
which puts the path into the action's cache key as well, so the shared build
cache could never be reused across two commits: building a commit recompiled and
re-stored the whole project even where not one line had changed. One commit of
one monorepo re-stored about 1.8 GB of cache, and because the go command trims
its cache by age — five days — and every one of those entries was hours old,
none of it was ever given back. A ref that moves a few times an hour filled a
96 GB root filesystem in about a day, and the free-space guard then refused every
build with `insufficient disk`.

Measured against that monorepo: the same source built cold at one path took 249
seconds and added 2.87 GB of cache; built at a second path it took 12 seconds,
added 2.4 MB, and produced a byte-identical binary. The project's own CI already
ran with `GOFLAGS: "-trimpath"`, so this also builds a deployment the way the
project builds its own releases.

**Cost.** Absolute paths are gone from the compiled binaries' debug info. That is
usually what a release wants — it also stops a release from carrying this host's
state directory around — but a project that resolves its own source location at
runtime, or wants full paths in its stack traces, is affected. `GOFLAGS` set in
the project's own build command overrides the value; an inherited one is kept
with `-trimpath` appended. The flag is ignored by the subcommands that do not
take it (`go mod`, `go generate`, `go env`), so a build script that runs them is
unaffected.

**Not changed.** Where the toolchain's cache lives (the shared `GOCACHE`, still
deliberately not per release) and that a build is per commit. This adds no cache
of taildeploy's own; it lets the one the toolchain already keeps do its job.

---

## A build checks free space before it starts

**Decision.** Before running a build, `up` requires `gc.min_free` free on the
state filesystem, sweeping unreferenced releases once if it is short; if it is
still short the build fails with `insufficient disk`, recorded like any other
build failure. `GET /api/health` reports `disk_free_bytes` for the same
filesystem.

**Why.** The incident's build failure was a compiler error partway through a
multi-minute monorepo compile, surfacing as `exit status 1` with the single
ENOSPC line buried in the output tail. Catching it up front makes it a named
failure with the numbers in it, and sweeping first means reclaimable space is
used before a build is refused.

**Cost.** A build can be refused when the filesystem is genuinely short;
`gc.min_free = 0` disables the check, and a filesystem whose free space cannot
be measured is allowed through rather than blocking every build.

---

## A release that exists is never discarded

**Decision.** `buildRelease` reads the `.built` marker again under the global
build lock, and acts on *that* reading rather than on the one its caller took
before it waited for the lock. A release directory with a marker is only ever
rebuilt in place; only a directory without one is discarded and re-materialized.

**Why.** The caller reads the marker to decide whether a build is worth starting
at all, which is what makes two deployments of the same project and commit share
one build. A **forced** rebuild used to skip the re-check — it is "force" — and
therefore acted on a reading taken before the lock. When three redeploys of one
commit were dispatched at once, each read "not built" while the commit had not
been built yet, and the second and third removed and re-cloned the release. The
first deployment had already started its application from that tree, and the
application finds its own source with `git rev-parse --show-toplevel`: the
checkout, and the `.git` inside it, went away underneath the running process, it
exited with status 1, and the record stayed `live` with no unit behind it.

**Cost.** A forced rebuild of a commit another deployment is running rewrites
that tree in place. The running application keeps its open files and its inode —
the built binary is replaced by rename, not written through — but anything it
resolves by path (its own source, a script it shells out to) sees the rebuilt
tree. That is what a redeploy of a single deployment already did; it is now also
true when two deployments share the release.

**Not changed.** What "the release is the checkout" means (docs/09, "A `process`
release is the kept checkout"), and that a failed build leaves no marker for a
later call to reuse.

---

## A restart with no unit starts from the record

**Decision.** `POST /api/deployments/{name}/restart` restarts the application
unit while systemd still has one, writing no state and emitting no event. A
restart that fails falls back to starting the deployment from its record: the
path startup recovery takes for a `live` record with no active unit.

**Why.** The application units are transient and created with
`systemd-run --collect`, which is what keeps a transient unit from outliving its
process. The cost is that a unit whose application has exited is *removed*, not
left inactive, so `systemctl restart` answers "Unit ... not found" — for exactly
the deployment an operator presses restart on. The endpoint answered `500`, and
the deployment stayed `live` with a dead unit behind it: nothing in the poll
would notice (the ref had not moved, so a converge is a no-op), and the only way
back was a daemon restart.

**Cost.** A restart that has to start from the record is not the cheap, silent
operation restarting a unit is: it writes the record (`starting`, then `live`
again) and re-resolves the ref, so a branch that moved while the application was
down comes back at the new commit — which is what the next poll would have done
anyway, only sooner. It does not renew a temporary deployment's deadline: a start
is not a revival, which is `resume`.

**Not changed.** `--collect`, and that a daemon start is where a `live` record is
re-driven. This makes the explicit restart reach that same path rather than
adding a second one.
