import { queryOptions, useQuery } from '@tanstack/react-query'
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

export function useRefs(project: string) {
  return useQuery(refsQuery(project))
}

export function useMe() {
  return useQuery(meQuery)
}
