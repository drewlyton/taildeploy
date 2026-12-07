import { Link, useNavigate } from 'react-router-dom'
import { errorMessage } from '../api/client'
import { useDeployments } from '../api/queries'
import type { Deployment } from '../api/types'
import { StateBadge } from '../components/StateBadge'

function shortCommit(sha: string): string {
  return sha === '' ? '—' : sha.slice(0, 7)
}

function stripScheme(url: string): string {
  return url.replace(/^https?:\/\//, '')
}

function age(iso: string): string {
  if (iso === '') return '—'
  const t = Date.parse(iso)
  if (Number.isNaN(t)) return '—'
  const s = Math.max(0, Math.round((Date.now() - t) / 1000))
  if (s < 60) return `${s}s ago`
  if (s < 3600) return `${Math.round(s / 60)}m ago`
  if (s < 86400) return `${Math.round(s / 3600)}h ago`
  return `${Math.round(s / 86400)}d ago`
}

export function Deployments() {
  const query = useDeployments()
  const navigate = useNavigate()

  if (query.isPending) {
    return <p className="muted">Loading deployments…</p>
  }

  if (query.isError) {
    return <div className="alert alert-error">{errorMessage(query.error)}</div>
  }

  const items: Deployment[] = query.data ?? []

  if (items.length === 0) {
    return (
      <div className="empty">
        <h2>No deployments yet</h2>
        <p>
          Point taildeploy at a repository and a branch. It builds it, runs it,
          and publishes it on your tailnet at its own address.
        </p>
        <Link className="btn btn-primary" to="/new">
          New deployment
        </Link>
      </div>
    )
  }

  return (
    <>
      <div className="page-head">
        <h1>Deployments</h1>
        <span className="spacer" />
        <Link className="btn btn-primary" to="/new">
          New deployment
        </Link>
      </div>
      <div className="card">
        <table className="deployments">
          <thead>
            <tr>
              <th>Name</th>
              <th>Repo</th>
              <th>Ref</th>
              <th>Commit</th>
              <th>State</th>
              <th>URL</th>
              <th>Updated</th>
            </tr>
          </thead>
          <tbody>
            {items.map((d) => (
              <tr
                key={d.name}
                className="row-link"
                onClick={() => {
                  void navigate(`/d/${encodeURIComponent(d.name)}`)
                }}
              >
                <td className="row-name">{d.name}</td>
                <td>{d.repo}</td>
                <td className="mono">
                  {d.ref === '' ? <span className="muted">pinned</span> : d.ref}
                </td>
                <td className="mono">{shortCommit(d.commit)}</td>
                <td>
                  <StateBadge state={d.state} />
                  {d.error !== '' && (
                    <div className="muted mono" style={{ marginTop: 4 }}>
                      {d.error}
                    </div>
                  )}
                </td>
                <td className="mono">
                  {d.url === '' ? (
                    <span className="muted">—</span>
                  ) : (
                    // eslint-disable-next-line jsx-a11y/click-events-have-key-events
                    <a
                      href={d.url}
                      target="_blank"
                      rel="noreferrer"
                      onClick={(e) => e.stopPropagation()}
                    >
                      {stripScheme(d.url)}
                    </a>
                  )}
                </td>
                <td className="muted">{age(d.updated_at)}</td>
              </tr>
            ))}
          </tbody>
        </table>
      </div>
    </>
  )
}
