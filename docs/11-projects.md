# Projects

**Status: implemented.** Stages A, B, C, and D landed and the specification
docs (`02` onward) were updated with them;
[09-decisions.md](09-decisions.md) records the decision ("A project, not a repo,
is the primitive").

**Not verified here:** the end-to-end harness (`hack/e2e/run-api.sh`) was not run
— it needs a real systemd host and a tailnet. That run is still to be done by
hand.

## 1. Vocabulary

| Term | Definition |
|---|---|
| **Project** | The top-level, operator-managed primitive. A name, a source, and the defaults that make that source deployable: a build, a run, and a lifecycle. **Flat**: one project is one deployable target, and a monorepo is several projects sharing one source. |
| **Source** | A clone URL. An attribute of a project, not a primitive. Two projects may name the same source. Nothing dedupes or coordinates between them. |
| **Deployment** | One instance of a project at a resolved ref: a node, a stable port block, and the effective build, run, and lifecycle, captured in its record. `deployment` is the domain, API, and UI term. |

The old term **repo** is gone as a noun for the primitive. It survives only in
`repo_url`, which really is a repository URL.

## 2. Why

`repos.json` entries were never repositories. An entry is `{name, url, build?,
run?}` where `name` is the identity and the URL is an attribute — and the URL is
not unique. Two entries can already share a URL. So the primitive already is "a
named deployment target whose source is a repo"; it was misnamed.

That misnaming is what blocks the monorepo story from reading correctly: a
monorepo is *two targets over one source*, which `repos.json` expresses as two
"repos" with the same URL, and which the UI presents as two identical-looking
repositories.

Good news, and the reason this is a rename rather than a re-architecture: the
layers below the picker already treat the entry as the primitive. Releases and
build logs are keyed by the entry **name**, not the URL
(`builds/<name>/<commit>`, `internal/build/build.go`,
`internal/reconcile/reconcile.go`), and the deployment record carries both the
name and the URL captured at creation. Nothing about the node, the port block,
or the build-then-swap path changes.

## 3. The model

### Project

```json
{
  "name": "acme-web",
  "url": "git@github.com:example/mono.git",
  "build": {"before": ["npm", "ci"], "command": ["npm", "run", "build"]},
  "run": {"command": ["npm", "start"], "health": "/", "env": {"APP_ENV": "staging"}},
  "ephemeral": true,
  "temporary": false,
  "ttl_days": 0
}
```

| Field | Meaning |
|---|---|
| `name` | The identity, the URL label, and the release directory key. Unique. Must be a safe single path segment (no `/`), as today. |
| `url` | Clone URL. Not unique. Two projects may share it. |
| `build`, `run` | The project's build and run scripts. `build` is optional (absent means no build step); `run.command` is required for the project to be deployable. There is no host default: the host supplies only the run health path, and the port block is host-wide (`port_block`). |
| `ephemeral` | Node ephemerality default. `*bool`: omitted means the constant (`true`). |
| `temporary`, `ttl_days` | Lifetime defaults. `temporary` is `*bool` (omitted = `false`); `ttl_days` is an int (0 = unset, 7 when temporary, negative is a `422`). |

### Deployment record

Unchanged except the rename: `project` (was `repo`), and `repo_url` kept
verbatim. The record stays the source of truth — a redeploy, a poll converge,
and recovery read the record, never `projects.json`. That is what lets a
deployment outlive its project's removal and what makes the project layer a
*creation-time* concern only.

### Precedence

Two chains, each `request → project → next`:

1. **Scripts:** request `build`/`run` → project `build`/`run`. No host command
   layer; `[defaults.run]` contributes only `health`, under both, and the port
   block is host-wide (`port_block`). `spec.MergeBuild`/`MergeRun`.
2. **Lifecycle:** request → project → constant.

## 4. Lifecycle resolution

The constants: `ephemeral` true, `temporary` false, `ttl_days` 7 when
temporary.

```
ephemeral = request.ephemeral ?? project.ephemeral ?? true
temporary = request.temporary ?? project.temporary ?? false
ttl_days  = if temporary:
              first non-zero of (request.ttl_days, project.ttl_days) else 7
            else: ignored (0)
expires_at = now + ttl_days, computed once, persisted
```

Rules and edge cases:

- A request must be able to say `temporary: false` over a temporary project, so
  the create request's `temporary` becomes a **`*bool`**. As a plain `bool` it
  could not express "off" against a project that says "on".
- `ttl_days` is checked non-negative at both writes: a negative project value is
  a `422` on the project write, a negative request value is a `422` on create —
  the same split the create path already uses for `ErrInvalidTTL`.
- `ttl_days` with `temporary` false is ignored, not an error — the existing
  behaviour, kept.
- Expiry and resume are unchanged: the deadline is computed once at create and
  persisted; a resume renews from the record's `ttl_days`.

This makes a "temporary preview" project mean what it says — create from it and
you get an expiring deployment without repeating `temporary`/`ttl_days` on every
request.

## 5. Deferred: the subdirectory

A project does **not** name a subdirectory, and the rename does not add one.
This is deliberate.

Where a monorepo target's directory is expressed today: in the argv.

- **Build.** `build.command` runs with `cmd.Dir` = the checkout root
  (`build.Spec.Dir`, set from the checkout in `reconcile.buildRelease`). A
  package is built with tool flags — `["npm","--prefix","web","ci"]`,
  `["make","-C","web"]`, `["cargo","build","-p","api"]` — or, when nothing
  suits, `["/bin/sh","-c","cd web && npm ci && npm run build"]`. Workspace
  tooling usually belongs at the root anyway.
- **Run.** `run.command` is executed with `WorkingDirectory=` = the checkout
  root (`reconcile.runApp`, `AppSpec.WorkingDir`), and `run.command` is the only
  argv that gets placeholder expansion. A package is run with
  `["${SRC}/web/run.sh"]`, with tool flags (`["npm","--prefix","web","start"]`),
  or with a shell wrapper.

So it is a *convenience*, not a capability. What a `path` field would buy, in
order of strength:

1. A correct `WorkingDirectory=` **without a shell**. An app that reads config
   relative to cwd — most Node servers, Django, Rails — needs cwd to be the
   package directory. Today the only way is
   `["/bin/sh","-c","cd web && exec node server.js"]`, which puts a shell
   between systemd and the application: permitted, and explicitly discouraged by
   the argv decision.
2. `${SRC}` meaning "this target's source" rather than "the checkout", so
   commands stay target-relative instead of repeating `web/`.
3. One declaration of the target's location instead of a `web/` in every argv.

Its cost is three interactions to define, document, and test: it shifts the
build cwd, the app's `WorkingDirectory`, and `${SRC}`; and it changes what a
relative build output (`-o ../x`) lands next to.

**Decision: do not add it now.** It is a convenience with three interactions,
for a need that has not bitten yet, and it is the one field that would turn "a
project is a recipe over a source" into "a project is a location in a source".
It is additive later — an empty `path` is exactly today's behaviour, so it is a
new optional field plus a record field, never a breaking change.

**Trigger to revisit:** the first target whose application needs a real cwd and
where the `sh -c` wrapper is unacceptable. If it arrives, scope it to the run
side first — `WorkingDirectory` and `${SRC}` — and leave builds at the checkout
root where workspace tooling lives.

## 6. What is deliberately not here

- **Host-level lifecycle defaults.** The chain is request → project → constant.
  A `[defaults.deployment]` block would add a third layer for a value with no
  host-wide meaning. If a host-wide default is ever wanted, it goes here as a
  recorded change, not silently.
- **A default ref per project.** The remote's default branch is already
  resolved, and previews are per-branch by design. A project default ref is
  plausible but unproven.
- **A per-project tag override.** The ACL tag comes from the daemon config. A
  per-project override is a security-relevant feature, not a rename.
- **Build sharing across projects with the same source.** Each project builds
  its own release. This inherits "Out of scope: build caching".
- **A grouping/nesting layer.** Flat was chosen: a target's fields are exactly a
  project's, and a target has no lifecycle of its own, so a second identity
  level would be a shallow type. If shared-url editing becomes painful, a group
  *label* is the cheap move, not a hierarchy.

## 7. Rename surface

Hard rename. No compatibility shims: no `/api/repos` alias, no legacy `repo`
read, no `repos.json` fallback.

| Layer | From | To |
|---|---|---|
| Disk | `<state>/repos.json` | `<state>/projects.json` |
| Record | `repo` | `project` (`repo_url` unchanged) |
| API | `/api/repos`, `/api/repos/{repo}`, `/api/repos/{repo}/refs` | `/api/projects`, `/api/projects/{project}`, `/api/projects/{project}/refs` |
| Deployment JSON | `repo` | `project` |
| Create request | `repo` | `project`; `temporary` becomes `*bool` |
| CLI | `taildeploy repo add\|ls\|rm` | `taildeploy project add\|ls\|rm` |
| Go | `internal/repos`, `repos.Repo` | `internal/projects`, `projects.Project` |
| Sentinels | `deploy.ErrRepoRequired`, `ErrUnknownRepo` | `ErrProjectRequired`, `ErrUnknownProject` |
| Build | `build.Run(…, repo, …)`, `Meta.Repo` | `… project …`, `Meta.Project` |
| Harness | `hack/e2e/write-repos.sh` | `write-projects.sh` |

`repos.json` is renamed by hand (`mv`); it is the same shape.

### Pre-rename state is refused, not migrated

The break is clean and loud. There is no compatibility read anywhere:

- A `repos.json` in the state directory is a hard error from `projects.Open`, so
  `serve` and every CLI verb fail with the one fix — delete the state directory
  and recreate. The alternative, silently ignoring the file, presents an empty
  project list while the old deployment records stay.
- A deployment record with no `project` (written before the rename, when the
  field was `repo`) cannot be re-driven: its release and log paths are keyed by
  the project name, so `projectFor` refuses it and recovery records it stopped
  rather than building into `builds//<commit>`.

Resetting is accepted: the state directory is disposable, and recreating a
deployment may get a new URL inside the node-reaping window (~1h, see
00-status).

## 8. Staged implementation

Each stage compiles and tests on its own, keeps `go build ./...` and
`go test ./...` working with no Node installed, and updates the docs it
invalidates.

### Stage A — the rename, no behaviour change (done)

- Move `internal/repos` → `internal/projects`; `repos.Repo` → `projects.Project`;
  file `projects.json`.
- `store.Deployment.Repo` → `Project` (`json:"project"`).
- `deploy.Request.Repo` → `Project`; rename the two sentinels; rename params in
  `reconcile`, `build`, `naming`.
- API: routes `/projects…`; `createRequest.repo` → `project`; deployment
  presentation field.
- CLI: `project add|ls|rm`.
- `web/`: client calls, types, and the project picker labels.
- Harness and docs: `write-repos.sh` → `write-projects.sh`, and the textual
  rename in docs 00, 01, 02, 04, 05, 06, 07, and the `09-decisions.md` entry.

**Exit:** `make test`, `make vet`, `go build -tags dev ./...`, and
`hack/e2e/run-api.sh` against a real host, now driving `/api/projects`. A
monorepo of two projects over one source deploys two deployments, each with its
own build/run, in `hack/e2e`.

**Not run:** the harness needs a real host; the Go and TypeScript checks are
green, the harness run is outstanding.

### Stage B — project lifecycle defaults (done)

- `projects.Project` gains `Ephemeral *bool`, `Temporary *bool`, `TTLDays int`;
  the write path rejects a negative `ttl_days` with a `422`.
- `createRequest.Temporary` becomes `*bool`.
- Resolve the lifecycle in `deploy.Create` (the one creation receiver) with the
  rules in §4, and keep persisting the resolved values.
- API: the project object gains the three fields, omitted when unset; the
  create request's new tri-state documented in 05-api.md.

**Exit:** table-driven tests for the resolution chain (request over project over
constant, in both directions for each boolean), plus one create from a temporary
project with no request fields that lands `temporary: true, ttl_days: 7` and an
`expires_at` in the record.

### Stage C — the projects management screen (done)

- Three routes: `/projects` (list), `/projects/new` (create), and
  `/projects/$name` (edit), plus a third sidebar destination.
- One shared `ProjectForm` for create and edit: `name`, `url`, `build.before`,
  `build.command`, `run.command`, `run.health`, `run.env`, and the
  lifecycle fields. The name is editable on create only. Commands are argv, and
  validation mirrors the server (`projects.Validate`, `runCommandError`,
  `envRowError`) and no more.
- The lifecycle fields are tri-state selects — inherit / always on / always off
  — mapping to omit / `true` / `false`, because the wire keeps "inherit the
  constant" distinct from an explicit `false`. `ttl_days` is revealed when the
  lifetime can be temporary; zero is the constant, not an error.
- The list shows the effective picture a create inherits, with Edit and Delete
  per project; Delete confirms, names the project, and says deployments made
  from it keep running. Empty, loading, and error states as on the deployments
  list.
- The deployment screens link back: the create form's no-projects hint and the
  detail screen's project value.

**Accepted limitation:** a project literally named `new` is shadowed by the
static `/projects/new` route and cannot be edited. Recorded in
[06-ui.md](06-ui.md); no special-case handling.

**Not run:** the same end-to-end harness as Stages A and B. The TypeScript
checks are green; the harness still needs a real systemd host and a tailnet.

### Stage D — settle the docs (done)

`02-architecture.md` (components, record table, vocabulary), `04-config.md`
(the `projects.json` reference), `05-api.md`, `06-ui.md`, `07-reconciler.md`,
and an entry in `09-decisions.md`: *"A project, not a repo, is the primitive"* —
the flat choice, the deferred subdirectory with its trigger, the no-compat cost,
and the vocabulary.
