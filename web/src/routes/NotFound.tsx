import { Link } from 'react-router-dom'

export function NotFound() {
  return (
    <div className="empty">
      <h2>Nothing here</h2>
      <p>That page does not exist.</p>
      <Link className="btn" to="/">
        Back to deployments
      </Link>
    </div>
  )
}
