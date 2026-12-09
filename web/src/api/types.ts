// Mirrors docs/05-api.md. Keep in step with the Go types.

export type State = 'building' | 'starting' | 'live' | 'failed' | 'stopped'

/** How a project's source becomes a release. Both commands are argv arrays, never
 * shell strings. */
export interface Build {
  command?: string[]
  before?: string[]
}

/** How a release runs. `command` is argv, never a shell string. How many ports
 * a deployment reserves is not here: every deployment is given the host's fixed
 * block, so there is no count to declare. */
export interface Run {
  command?: string[]
  health?: string
  /** Non-secret environment written into the application unit as
   * `Environment=`, merged key by key with the project's declared env (the request
   * wins). Values are visible in this record and in `systemctl show`, so
   * secrets belong in the deployment's env file instead. */
  env?: Record<string, string>
}

export interface Deployment {
  name: string
  project: string
  ref: string
  commit: string
  build: Build
  run: Run
  /** Whether the node is registered as ephemeral (control reaps it offline). */
  ephemeral: boolean
  /** Whether this deployment expires and is stopped automatically. */
  temporary: boolean
  /** The lifetime the deployment was created with, in whole days. Zero when
   * the deployment is persistent. */
  ttl_days: number
  /** When a temporary deployment is stopped, RFC3339 UTC. Empty when the
   * deployment is persistent. */
  expires_at: string
  state: State
  /** Empty until the node has reported it. Never computed on the client. */
  url: string
  ports: number[]
  tag: string
  /** True when ref is set, meaning the reconciler watches it. */
  tracked: boolean
  /** Set only when state is failed. */
  error: string
  created_at: string
  updated_at: string
  built_at: string
}

/** The body of POST /api/deployments. Only project is required: the build and
 * start commands fall back to the project's configured defaults, the branch to
 * the project's default branch, `ephemeral` to the project's default and then
 * true, and `temporary` to the project's default and then false. A temporary
 * deployment's ttl_days defaults to the project's and then 7. */
export interface CreateDeployment {
  project: string
  branch?: string
  name?: string
  ephemeral?: boolean
  /** When true, the deployment expires after `ttl_days` and is stopped
   * automatically. */
  temporary?: boolean
  /** The lifetime of a temporary deployment in whole days. Defaults to 7. */
  ttl_days?: number
  build?: Build
  run?: Run
}

/** GET /api/projects/{project}/refs. `default` is the remote's default branch when
 * the daemon reports it; it is optional because that endpoint may be older than
 * this client, and the form must not block on it. */
export interface RefsResponse {
  refs: string[]
  default?: string
}

/** GET /api/projects/{project}: one project entry. `build`, `run`, `ephemeral`,
 * `temporary`, and `ttl_days` are omitted when the project declares none, so a
 * form can tell "not set" from an explicit value. A project written through the
 * API must carry `run.command`; a `run`-less entry can still be read (one added
 * by the CLI), but it cannot be deployed. */
export interface Project {
  name: string
  url: string
  build?: Build
  run?: Run
  /** Default node ephemerality for creates from this project. Omitted = true. */
  ephemeral?: boolean
  /** Default lifetime for creates from this project. Omitted = false. */
  temporary?: boolean
  /** Default lifetime in days when temporary. Omitted = 7. */
  ttl_days?: number
}

/** The body of a project write: POST /api/projects, and PUT
 * /api/projects/{project}. It carries the same entry as `Project`, but its
 * optional fields mean the opposite of `CreateDeployment`'s. A create request's
 * omitted field falls back; a project write is a whole-entry replacement, so an
 * omitted `build`, `run`, `ephemeral`, `temporary`, or `ttl_days` **clears** the
 * project's value — a client editing an entry sends back every field it read.
 * `run` must carry a command: there is no host default to inherit, so the API
 * refuses a write without one. For the lifecycle fields, clearing means
 * "inherit the constant"
 * (`ephemeral` true, `temporary` false, `ttl_days` 7 when temporary), so it
 * stays distinct from an explicit `false`. */
export interface ProjectWrite {
  name: string
  url: string
  build?: Build
  run?: Run
  ephemeral?: boolean
  temporary?: boolean
  ttl_days?: number
}

export interface Me {
  login: string
  name: string
  authenticated: boolean
}

export interface ApiErrorBody {
  code: string
  message: string
}

/** States in which a mutation is already running and a second is refused. */
export const BUSY_STATES: ReadonlySet<State> = new Set<State>(['building', 'starting'])
