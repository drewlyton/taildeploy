import { Link, useNavigate, useParams } from 'react-router-dom'
import { useMutation, useQueryClient } from '@tanstack/react-query'
import { api, errorMessage } from '../api/client'
import { useDeployment } from '../api/queries'
import { ConfirmButton } from '../components/ConfirmButton'
import { LogPane } from '../components/LogPane'
import { StateBadge } from '../components/StateBadge'
import { UrlField } from '../components/UrlField'

function when(iso: string): string {
  if (iso === '') return '—'
  const t = Date.parse(iso)
  if (Number.isNaN(t)) return '—'
  return new Date(t).toLocaleString()
}

export function DeploymentDetail() {
  const { name = '' } = useParams<{ name: string }>()
  const query = useDeployment(name)
  const navigate = useNavigate()
  const queryClient = useQueryClient()

  const act = useMutation({
    mutationFn: (fn: () => Promise<unknown>) => fn(),
    onSuccess: () => {
      void queryClient.invalidateQueries({ queryKey: ['deployments'] })
      void queryClient.invalidateQueries({ queryKey: ['deployment', name] })
    },
  })

  if (query.isPending) return <p className="muted">Loading…</p>

  if (query.isError) {
    return (
      <div className="alert alert-error">
        {errorMessage(query.error)} <Link to="/">Back to deployments</Link>
      </div>
    )
  }

  const d = query.data
  if (d === undefined) return <p className="muted">Not found.</p>

  const busy = act.isPending

  return (
    <>
      <div className="page-head">
        <h1>{d.name}</h1>
        <StateBadge state={d.state} />
        <span className="spacer" />
        <Link className="btn" to="/">
          All deployments
        </Link>
      </div>

      {d.state === 'failed' && d.error !== '' && (
        <div className="alert alert-error">
          <strong>Failed.</strong> {d.error}
        </div>
      )}

      {act.isError && (
        <div className="alert alert-error">{errorMessage(act.error)}</div>
      )}

      <div className="card">
        <h2>URL</h2>
        <UrlField url={d.url} />
        <div className="actions" style={{ marginTop: 14 }}>
          <button
            type="button"
            className="btn"
            disabled={busy}
            onClick={() => act.mutate(() => api.redeploy(d.name))}
          >
            Redeploy
          </button>
          <button
            type="button"
            className="btn"
            disabled={busy || d.state === 'stopped'}
            onClick={() => act.mutate(() => api.restart(d.name))}
          >
            Restart
          </button>
          <button
            type="button"
            className="btn"
            disabled={busy || d.state === 'stopped'}
            onClick={() => act.mutate(() => api.stop(d.name))}
          >
            Stop
          </button>
          <ConfirmButton
            label="Delete"
            subject={d.name}
            className="btn btn-danger"
            disabled={busy}
            onConfirm={() =>
              act.mutate(async () => {
                await api.remove(d.name)
                void navigate('/')
                return undefined
              })
            }
          />
        </div>
      </div>

      <div className="card">
        <h2>Details</h2>
        <dl className="meta">
          <dt>Repo</dt>
          <dd>{d.repo}</dd>
          <dt>Ref</dt>
          <dd>{d.ref === '' ? 'pinned — deploy on demand' : d.ref}</dd>
          <dt>Commit</dt>
          <dd>{d.commit === '' ? '—' : d.commit.slice(0, 12)}</dd>
          <dt>Kind</dt>
          <dd>{d.kind}</dd>
          <dt>Ports</dt>
          <dd>{d.ports.length === 0 ? '—' : d.ports.join(', ')}</dd>
          <dt>Tag</dt>
          <dd>{d.tag === '' ? '—' : d.tag}</dd>
          <dt>Tracked</dt>
          <dd>{d.tracked ? 'yes — rebuilds when the ref moves' : 'no'}</dd>
          <dt>Created</dt>
          <dd>{when(d.created_at)}</dd>
          <dt>Built</dt>
          <dd>{when(d.built_at)}</dd>
          <dt>Updated</dt>
          <dd>{when(d.updated_at)}</dd>
        </dl>
      </div>

      <div className="card">
        <h2>Logs</h2>
        <div className="logs">
          <LogPane name={d.name} stream="build" title="Build" />
          <LogPane name={d.name} stream="app" title="Application" />
        </div>
      </div>
    </>
  )
}
