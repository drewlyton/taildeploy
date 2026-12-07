// Mirrors docs/05-api.md. Keep in step with the Go types.

export type Kind = 'process' | 'static' | 'external'

export type State = 'building' | 'starting' | 'live' | 'failed' | 'stopped'

export interface Deployment {
  name: string
  repo: string
  ref: string
  commit: string
  kind: Kind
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

export interface Repo {
  name: string
}

export interface RefsResponse {
  refs: string[]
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

export interface Envelope<T> {
  data: T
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
