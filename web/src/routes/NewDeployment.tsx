import { useMemo, useState } from 'react'
import { useNavigate } from 'react-router-dom'
import { useMutation, useQueryClient } from '@tanstack/react-query'
import { api, errorMessage } from '../api/client'
import { useRefs, useRepos } from '../api/queries'
import type { CreateDeployment } from '../api/types'

/**
 * A real repository has thousands of heads, so the ref picker filters
 * client-side and shows only the first slice of matches. Ask a human to scroll
 * a five-thousand-entry select and they will find another way to deploy.
 */
const VISIBLE_REFS = 200

/**
 * Split a command line into argv on whitespace. This is deliberately not
 * shell-aware: `run.command` is an argv array, never a shell string, so the UI
 * must not imply quoting or pipes work. Each token is one argument.
 */
function argv(s: string): string[] | undefined {
  const parts = s.trim().split(/\s+/).filter((p) => p !== '')
  return parts.length > 0 ? parts : undefined
}

export function NewDeployment() {
  const repos = useRepos()
  const [repo, setRepo] = useState('')
  const [branch, setBranch] = useState('')
  const [buildCommand, setBuildCommand] = useState('')
  const [startCommand, setStartCommand] = useState('')
  const [name, setName] = useState('')
  const [ephemeral, setEphemeral] = useState(true)
  const [filter, setFilter] = useState('')

  const refs = useRefs(repo)
  const navigate = useNavigate()
  const queryClient = useQueryClient()

  const create = useMutation({
    mutationFn: (body: CreateDeployment) => api.create(body),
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
  const canSubmit = repo !== '' && !create.isPending

  const submit = () => {
    const body: CreateDeployment = { repo, ephemeral }
    if (branch !== '') body.branch = branch
    if (name.trim() !== '') body.name = name.trim()
    const build = argv(buildCommand)
    const run = argv(startCommand)
    if (build) body.build = { command: build }
    if (run) body.run = { command: run }
    create.mutate(body)
  }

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
              setBranch('')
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
          <label htmlFor="filter">Branch (optional)</label>
          <input
            id="filter"
            type="text"
            placeholder="filter…"
            value={filter}
            disabled={repo === ''}
            onChange={(e) => setFilter(e.target.value)}
          />
          <select
            aria-label="Matching branches"
            value={branch}
            disabled={repo === '' || refs.isPending}
            onChange={(e) => setBranch(e.target.value)}
          >
            <option value="">
              {repo === ''
                ? 'Choose a repository first'
                : refs.isPending
                  ? 'Loading branches…'
                  : 'Default branch'}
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
          <div className="hint">
            Left empty, the repo's default branch is used and the deployment is
            named after the repository alone.
          </div>
        </div>

        <div className="field">
          <label htmlFor="build">Build command (optional)</label>
          <input
            id="build"
            type="text"
            className="mono"
            placeholder="npm ci"
            value={buildCommand}
            onChange={(e) => setBuildCommand(e.target.value)}
          />
          <div className="hint">
            Argv, space-separated — no shell, so quoting and pipes do not work.
            Left empty, the repo's configured build is used.
          </div>
        </div>

        <div className="field">
          <label htmlFor="start">Start command</label>
          <input
            id="start"
            type="text"
            className="mono"
            placeholder="npm start"
            value={startCommand}
            onChange={(e) => setStartCommand(e.target.value)}
          />
          <div className="hint">
            Argv, space-separated. Left empty, the repo's configured run command
            is used.
          </div>
        </div>

        <div className="field">
          <label htmlFor="name">Name (optional)</label>
          <input
            id="name"
            type="text"
            placeholder="derived from the repo and branch"
            value={name}
            onChange={(e) => setName(e.target.value)}
          />
          <div className="hint">
            {name.trim() === ''
              ? 'The node name, and therefore the URL label.'
              : `Becomes https://${name.trim()}.<tailnet>.ts.net`}
          </div>
        </div>

        <div className="field field-check">
          <label htmlFor="ephemeral">
            <input
              id="ephemeral"
              type="checkbox"
              checked={ephemeral}
              onChange={(e) => setEphemeral(e.target.checked)}
            />{' '}
            Ephemeral node
          </label>
          <div className="hint">
            Control reaps an ephemeral node when it goes offline. A preview
            should be ephemeral; a long-running service should not.
          </div>
        </div>

        <button
          type="button"
          className="btn btn-primary"
          disabled={!canSubmit}
          onClick={submit}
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
