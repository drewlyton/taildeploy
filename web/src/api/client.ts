import type {
  ApiErrorBody,
  CreateDeployment,
  Deployment,
  Me,
  Project,
  ProjectWrite,
  RefsResponse,
} from './types'

/** A non-2xx response, carrying the API's error code so callers can branch. */
export class ApiFailure extends Error {
  readonly status: number
  readonly code: string

  constructor(status: number, code: string, message: string) {
    super(message)
    this.name = 'ApiFailure'
    this.status = status
    this.code = code
  }
}

/** A message for the user from any thrown value. */
export function errorMessage(err: unknown): string {
  if (err instanceof ApiFailure) return err.message
  if (err instanceof Error) return err.message
  return String(err)
}

async function request<T>(path: string, init?: RequestInit): Promise<T> {
  const res = await fetch(path, {
    ...init,
    headers: { 'Content-Type': 'application/json', ...(init?.headers ?? {}) },
  })

  if (res.status === 204) {
    return undefined as T
  }

  const text = await res.text()
  let parsed: unknown
  if (text !== '') {
    try {
      parsed = JSON.parse(text)
    } catch {
      parsed = undefined
    }
  }

  if (!res.ok) {
    const body = parsed as { error?: ApiErrorBody } | undefined
    throw new ApiFailure(
      res.status,
      body?.error?.code ?? 'unknown',
      body?.error?.message ?? res.statusText,
    )
  }

  return parsed as T
}

function enc(s: string): string {
  return encodeURIComponent(s)
}

export const api = {
  me: () => request<Me>('/api/me'),

  /** The configured project names. The API answers {"projects":[name,...]}. */
  projects: async (): Promise<string[]> => {
    const r = await request<{ projects?: string[] }>('/api/projects')
    return r?.projects ?? []
  },

  /** One project entry, including the lifecycle defaults a create inherits. */
  project: (name: string) => request<Project>(`/api/projects/${enc(name)}`),

  /** Add a project. A duplicate name is a 409 and an entry that could never run
   * is a 422; the URL is not fetched, so an unreachable remote is accepted here
   * and fails later, at refs or create. */
  createProject: (body: ProjectWrite) =>
    request<Project>('/api/projects', {
      method: 'POST',
      body: JSON.stringify(body),
    }),

  /** Replace a project entry, whole. The path is the entry's identity and the
   * body's `name` must equal it — the API refuses a mismatch with a 422,
   * because an edit cannot rename — so the caller passes the same name in both.
   * An omitted override is cleared, not kept: what is sent is what the entry
   * becomes. */
  updateProject: (name: string, body: ProjectWrite) =>
    request<Project>(`/api/projects/${enc(name)}`, {
      method: 'PUT',
      body: JSON.stringify(body),
    }),

  /** Remove a project entry. The API answers 204 with no body, so this resolves
   * undefined. A deployment made from the project is not touched. */
  removeProject: (name: string) =>
    request<void>(`/api/projects/${enc(name)}`, { method: 'DELETE' }),

  /** A project's remote heads, plus its default branch when the daemon reports
   * one. The API sends "" when the remote has no HEAD branch, which is "not
   * known" for the UI, so it is normalised to undefined. */
  refs: async (project: string): Promise<RefsResponse> => {
    const r = await request<RefsResponse>(`/api/projects/${enc(project)}/refs`)
    const def = r?.default
    return { refs: r?.refs ?? [], default: def ? def : undefined }
  },

  deployments: async (): Promise<Deployment[]> => {
    const d = await request<Deployment[]>('/api/deployments')
    return d ?? []
  },

  deployment: (name: string) => request<Deployment>(`/api/deployments/${enc(name)}`),

  create: (body: CreateDeployment) =>
    request<Deployment>('/api/deployments', {
      method: 'POST',
      body: JSON.stringify(body),
    }),

  restart: (name: string) =>
    request<Deployment>(`/api/deployments/${enc(name)}/restart`, { method: 'POST' }),

  redeploy: (name: string) =>
    request<Deployment>(`/api/deployments/${enc(name)}/redeploy`, { method: 'POST' }),

  /** Bring a deliberately stopped deployment back up at the same URL. */
  resume: (name: string) =>
    request<Deployment>(`/api/deployments/${enc(name)}/resume`, { method: 'POST' }),

  stop: (name: string) =>
    request<Deployment>(`/api/deployments/${enc(name)}/stop`, { method: 'POST' }),

  remove: (name: string) =>
    request<void>(`/api/deployments/${enc(name)}`, { method: 'DELETE' }),
}

/** The URL of a streaming log response. `follow=1` keeps the response open. */
export function logStreamUrl(name: string, stream: 'app' | 'build'): string {
  return `/api/deployments/${enc(name)}/logs?stream=${stream}&follow=1&tail=200`
}
