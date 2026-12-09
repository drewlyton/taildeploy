import { queryOptions, useQueries, useQuery } from '@tanstack/react-query'
import { api } from './client'
import type { Deployment, Me, Project, RefsResponse } from './types'

// The API's deployments list is small and cheap, so it is polled as a fallback
// for the event stream rather than paged. See docs/05-api.md.

const deploymentsQuery = queryOptions<Deployment[]>({
  queryKey: ['deployments'],
  queryFn: api.deployments,
  refetchInterval: 10_000,
  refetchOnWindowFocus: true,
})

const deploymentQuery = (name: string) =>
  queryOptions<Deployment>({
    queryKey: ['deployment', name],
    queryFn: () => api.deployment(name),
    refetchInterval: 5_000,
  })

const projectsQuery = queryOptions<string[]>({
  queryKey: ['projects'],
  queryFn: api.projects,
  staleTime: 5 * 60_000,
})

const projectQuery = (name: string) =>
  queryOptions<Project>({
    queryKey: ['project', name],
    queryFn: () => api.project(name),
    enabled: name !== '',
    staleTime: 60_000,
  })

const refsQuery = (project: string) =>
  queryOptions<RefsResponse>({
    queryKey: ['refs', project],
    queryFn: () => api.refs(project),
    enabled: project !== '',
    staleTime: 60_000,
  })

const meQuery = queryOptions<Me>({
  queryKey: ['me'],
  queryFn: api.me,
  staleTime: 60 * 60_000,
  retry: false,
})

export function useDeployments() {
  return useQuery(deploymentsQuery)
}

export function useDeployment(name: string) {
  return useQuery(deploymentQuery(name))
}

export function useProjects() {
  return useQuery(projectsQuery)
}

export function useProject(name: string) {
  return useQuery(projectQuery(name))
}

/** What `useProjectList` returns: the entries plus the aggregate query state a
 * list screen renders directly. */
export interface ProjectList {
  /** The entries loaded so far, in the order the names came back. An entry whose
   * request is still in flight, or that failed, is simply absent. */
  projects: Project[]
  /** True while the names or any entry has not yet settled. */
  isPending: boolean
  isError: boolean
  error: Error | null
  refetch: () => void
}

/**
 * The full project entries a management screen renders, fanned out from the
 * names `GET /api/projects` lists into one `GET /api/projects/{name}` per name.
 * Fanning out is acceptable here because a tailnet host holds tens of projects
 * at most and each entry is a small JSON read, so the request count is bounded;
 * the alternative, a bulk entries endpoint, would be a second way to read the
 * same file and the create form's picker needs only the names anyway.
 *
 * Each entry is `projectQuery`, so it shares the create form's prefill query
 * key (`['project', name]`) and `staleTime` — one cache entry per project for
 * both the list screen and that form.
 *
 * Invalidation contract: after any project write the caller must invalidate
 * both `['projects']` and `['project', name]`. `['projects']` feeds the
 * deployment create form's project `<select>`, which reads it with a 5-minute
 * `staleTime`, so without invalidating it a removed project would keep being
 * listed there; `['project', name]` is the entry an edit reads back.
 */
export function useProjectList(): ProjectList {
  const namesQuery = useProjects()
  const names = namesQuery.data ?? []

  const entries = useQueries({ queries: names.map((name) => projectQuery(name)) })

  const projects = entries.flatMap((entry) =>
    entry.data === undefined ? [] : [entry.data],
  )
  const isPending = namesQuery.isPending || entries.some((entry) => entry.isPending)
  const isError = namesQuery.isError || entries.some((entry) => entry.isError)
  const error =
    namesQuery.error ?? entries.find((entry) => entry.error)?.error ?? null

  // Refetch the names and every entry. A changed name list yields new entry
  // queries on the next render; the entries refetch covers a list that did not
  // change but whose contents did.
  const refetch = () => {
    void namesQuery.refetch()
    for (const entry of entries) void entry.refetch()
  }

  return { projects, isPending, isError, error, refetch }
}

export function useRefs(project: string) {
  return useQuery(refsQuery(project))
}

export function useMe() {
  return useQuery(meQuery)
}
