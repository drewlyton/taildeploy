import { queryOptions, useQuery } from '@tanstack/react-query'
import { api } from './client'
import type { Deployment, Me, Repo } from './types'

// The API's deployments list is small and cheap, so it is polled as a fallback
// for the event stream rather than paged. See docs/05-api.md.

export const deploymentsQuery = queryOptions<Deployment[]>({
  queryKey: ['deployments'],
  queryFn: api.deployments,
  refetchInterval: 10_000,
  refetchOnWindowFocus: true,
})

export const deploymentQuery = (name: string) =>
  queryOptions<Deployment>({
    queryKey: ['deployment', name],
    queryFn: () => api.deployment(name),
    refetchInterval: 5_000,
    enabled: name !== '',
  })

export const reposQuery = queryOptions<Repo[]>({
  queryKey: ['repos'],
  queryFn: api.repos,
  staleTime: 5 * 60_000,
})

export const refsQuery = (repo: string) =>
  queryOptions<string[]>({
    queryKey: ['refs', repo],
    queryFn: () => api.refs(repo),
    enabled: repo !== '',
    staleTime: 60_000,
  })

export const meQuery = queryOptions<Me>({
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

export function useRepos() {
  return useQuery(reposQuery)
}

export function useRefs(repo: string) {
  return useQuery(refsQuery(repo))
}

export function useMe() {
  return useQuery(meQuery)
}
