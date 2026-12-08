import { Link, Outlet } from '@tanstack/react-router'
import { useDeploymentEvents } from './api/events'
import { useMe } from './api/queries'

/**
 * The application shell: header, identity, and the router's outlet.
 *
 * The event subscription lives here, above every route, so there is exactly one
 * SSE connection for the whole app. Events invalidate queries rather than
 * carrying state, so no screen needs its own connection.
 */
export function AppLayout() {
  useDeploymentEvents()
  const me = useMe()

  return (
    <div className="min-h-dvh bg-background text-foreground">
      <header className="sticky top-0 z-40 border-b border-border bg-background/90 backdrop-blur">
        <div className="mx-auto flex h-14 w-full max-w-6xl items-center gap-6 px-4">
          <Link to="/" className="text-sm font-semibold tracking-tight">
            taildeploy
          </Link>
          <nav className="flex items-center gap-4 text-sm">
            <Link
              to="/"
              activeOptions={{ exact: true }}
              activeProps={{ className: 'text-foreground' }}
              className="text-muted-foreground transition-colors hover:text-foreground"
            >
              Deployments
            </Link>
            <Link
              to="/new"
              activeProps={{ className: 'text-foreground' }}
              className="text-muted-foreground transition-colors hover:text-foreground"
            >
              New deployment
            </Link>
          </nav>
          <span className="flex-1" />
          {/* Identity is only shown when the node injects it. Rendering an
              empty box would imply authentication that is not there. */}
          {me.data?.authenticated === true && (
            <span
              className="max-w-56 truncate text-sm text-muted-foreground"
              title={me.data.name !== '' ? me.data.name : me.data.login}
            >
              {me.data.login}
            </span>
          )}
        </div>
      </header>
      <main className="mx-auto w-full max-w-6xl px-4 py-6">
        <Outlet />
      </main>
    </div>
  )
}
