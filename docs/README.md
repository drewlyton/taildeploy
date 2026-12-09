# taildeploy docs

The working plan and the specification. These are the source of truth for
anyone — human or agent — working on this repository.

| Doc | Use it for |
|---|---|
| [00-status.md](00-status.md) | **Start here.** Where the work is. Update it every session. |
| [01-plan.md](01-plan.md) | Phases, tasks, and exit criteria |
| [02-architecture.md](02-architecture.md) | The shape: one rule, one kind, components, data model |
| [03-runtime.md](03-runtime.md) | systemd units, node lifecycle, startup order |
| [04-config.md](04-config.md) | The `taildeploy.toml` reference |
| [05-api.md](05-api.md) | The HTTP API contract |
| [06-ui.md](06-ui.md) | The React application |
| [07-reconciler.md](07-reconciler.md) | The keep-up-to-date loop and its invariants |
| [08-testing.md](08-testing.md) | Test strategy, including what works with no tailnet |
| [09-decisions.md](09-decisions.md) | Settled decisions and why |
| [10-spikes.md](10-spikes.md) | Measured results, with numbers |
| [11-projects.md](11-projects.md) | Design: Projects as the primitive, and the monorepo story |
| [handoff.md](handoff.md) | Self-contained brief for an agent with no project context |

## How to use these

`00-status.md` is the living document — it changes constantly.
`01-plan.md` changes when scope changes. `02` onward is specification and should
only change when the design changes, and then with an entry in
`09-decisions.md`.

Picking this up cold: read `00-status.md`, then `02-architecture.md`, then the
spec doc for whatever you are about to touch. If the task is to build the whole
thing from nothing, read `handoff.md` instead — it assumes no repository.

## Conventions

- Requirements are stated in the imperative, without hedging. If something is a
  requirement, it says `must`. If it is a preference, it says `prefer`.
- Every number in these docs was measured, and `10-spikes.md` says how. Do not
  replace a measured number with an estimate.
- Anything not written down here is not a requirement.
