// Mirrors docs/05-api.md. Keep in step with the Go types.

export type Kind = 'process' | 'static' | 'external'

export type State = 'building' | 'starting' | 'live' | 'failed' | 'stopped'

/** How a repository becomes a release. Both commands are argv arrays, never
 * shell strings. */
export interface Build {
  command?: string[]
  before?: string[]
  output?: string
}

/** How a release runs. `command` is argv, never a shell string. */
export interface Run {
  command?: string[]
  ports?: number
  health?: string
}

export interface Deployment {
  name: string
  repo: string
  ref: string
  commit: string
  kind: Kind
  build: Build
  run: Run
  /** Whether the node is registered as ephemeral (control reaps it offline). */
  ephemeral: boolean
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

/** The body of POST /api/deployments. Only repo is required: the build and
 * start commands fall back to the repo's configured defaults, the branch to
 * the repo's default branch, and ephemeral to true. */
export interface CreateDeployment {
  repo: string
  branch?: string
  name?: string
  ephemeral?: boolean
  build?: Build
  run?: Run
}

export interface Repo {
  name: string
}

/** GET /api/repos/{repo}/refs. `default` is the remote's default branch when
 * the daemon reports it; it is optional because that endpoint may be older than
 * this client, and the form must not block on it. */
export interface RefsResponse {
  refs: string[]
  default?: string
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

export interface TransitionEvent {
  name: string
  state: State
  url: string
  commit: string
  at: string
}

export interface RemovedEvent {
  name: string
}

export const TERMINAL_STATES: ReadonlySet<State> = new Set<State>(['failed', 'stopped'])

export function isTerminal(state: State): boolean {
  return TERMINAL_STATES.has(state)
}

/** States in which a mutation is already running and a second is refused. */
export const BUSY_STATES: ReadonlySet<State> = new Set<State>(['building', 'starting'])
