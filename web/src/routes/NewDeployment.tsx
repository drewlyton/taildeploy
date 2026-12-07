import { useMemo, useState } from 'react'
import { useNavigate } from 'react-router-dom'
import { useMutation, useQueryClient } from '@tanstack/react-query'
import { api, errorMessage } from '../api/client'
import { useRefs, useRepos } from '../api/queries'

/**
 * A real repository has thousands of heads, so the ref picker filters
 * client-side and shows only the first slice of matches. Ask a human to scroll
 * a five-thousand-entry select and they will find another way to deploy.
 */
const VISIBLE_REFS = 200

export function NewDeployment() {
  const repos = useRepos()
  const [repo, setRepo] = useState('')
  const [ref, setRef] = useState('')
  const [name, setName] = useState('')
  const [filter, setFilter] = useState('')

  const refs = useRefs(repo)
  const navigate = useNavigate()
  const queryClient = useQueryClient()

  const create = useMutation({
    mutationFn: () => api.create(repo, ref, name.trim()),
    onSuccess: (d) => {
      void queryClient.invalidateQueries({ queryKey: ['deployments'] })
      void navigate(`/d/${encodeURIComponent(d.name)}`)
    },
  })

  const matches = useMemo(() => {
    const all = refs.data ?? []
    const needle = filter.trim().toLowerCase()
    const hit = needle === '' ? all : all.filter((r) => r.toLowerCase().includes(needle))
    return { shown: hit.slice(0, VISIBLE_REFS), total: hit.length }
  }, [refs.data, filter])

  const repoList = repos.data ?? []
  const canSubmit = repo !== '' && ref !== '' && !create.isPending

  return (
    <>
      <div className="page-head">
        <h1>New deployment</h1>
      </div>

      {create.isError && (
        <div className="alert alert-error">{errorMessage(create.error)}</div>
      )}

      <div className="card">
        <div className="field">
          <label htmlFor="repo">Repository</label>
          <select
            id="repo"
            value={repo}
            disabled={repos.isPending}
            onChange={(e) => {
              setRepo(e.target.value)
              setRef('')
              setFilter('')
            }}
          >
            <option value="">
              {repos.isPending ? 'Loading…' : 'Choose a repository'}
            </option>
            {repoList.map((r) => (
              <option key={r.name} value={r.name}>
                {r.name}
              </option>
            ))}
          </select>
          {repoList.length === 0 && !repos.isPending && (
            <div className="hint">
              No repositories are configured. Add a <span className="mono">[[repo]]</span>{' '}
              block to the config file.
            </div>
          )}
        </div>

        <div className="field">
          <label htmlFor="filter">Branch or tag</label>
          <input
            id="filter"
            type="text"
            placeholder="filter…"
            value={filter}
            disabled={repo === ''}
            onChange={(e) => setFilter(e.target.value)}
          />
          <select
            aria-label="Matching refs"
            value={ref}
            disabled={repo === '' || refs.isPending}
            onChange={(e) => setRef(e.target.value)}
          >
            <option value="">
              {repo === ''
                ? 'Choose a repository first'
                : refs.isPending
                  ? 'Loading refs…'
                  : 'Choose a ref'}
            </option>
            {matches.shown.map((r) => (
              <option key={r} value={r}>
                {r}
              </option>
            ))}
          </select>
          {matches.total > matches.shown.length && (
            <div className="hint">
              Showing {matches.shown.length} of {matches.total}. Keep typing to narrow.
            </div>
          )}
        </div>

        <div className="field">
          <label htmlFor="name">Name (optional)</label>
          <input
            id="name"
            type="text"
            placeholder="derived from the repo and ref"
            value={name}
            onChange={(e) => setName(e.target.value)}
          />
          <div className="hint">
            {name.trim() === ''
              ? 'The node name, and therefore the URL label.'
              : `Becomes https://${name.trim()}.<tailnet>.ts.net`}
          </div>
        </div>

        <button
          type="button"
          className="btn btn-primary"
          disabled={!canSubmit}
          onClick={() => create.mutate()}
        >
          {create.isPending ? 'Starting…' : 'Deploy'}
        </button>
        <span className="hint" style={{ marginLeft: 12 }}>
          The build runs in the background. You will be taken to the deployment
          so you can watch it.
        </span>
      </div>
    </>
  )
}
