import { useMemo } from 'react'
import type { ReactNode } from 'react'
import { Link, createRoute, useNavigate } from '@tanstack/react-router'
import type { Deployment } from '../api/types'
import { useDeployments } from '../api/queries'
import { errorMessage } from '../api/client'
import { StateBadge } from '../components/StateBadge'
import { Alert, AlertDescription, AlertTitle } from '../components/ui/alert'
import { Button } from '../components/ui/button'
import { age, expiresIn, shortCommit, stripScheme } from '../lib/format'
import { rootRoute } from './__root'

/*
 * The deployments list. See docs/06-ui.md.
 *
 * Two properties drive the shape here. First, the URL is the object of value,
 * so it gets its own column and opens in a new tab without the row's click
 * swallowing it. Second, the list is polled every 10s, so the table keeps a
 * fixed layout and reserves every cell's line: a refresh must not move a row.
 */

/** Column labels and widths, in order. Fixed widths because the table is
 * `table-fixed`, which is what stops a poll from reflowing the columns. */
const COLUMNS = ['Name', 'Repo', 'Ref', 'Commit', 'State', 'URL', 'Updated'] as const
const COL_WIDTHS = ['22%', '13%', '13%', '9%', '11%', '22%', '10%'] as const

/** Newest first by creation time, falling back to the last update, with the
 * name as a stable tie-break so equal timestamps never reorder on a poll. */
function byNewest(a: Deployment, b: Deployment): number {
  const at = Date.parse(a.created_at !== '' ? a.created_at : a.updated_at)
  const bt = Date.parse(b.created_at !== '' ? b.created_at : b.updated_at)
  const av = Number.isNaN(at) ? 0 : at
  const bv = Number.isNaN(bt) ? 0 : bt
  if (av !== bv) return bv - av
  return a.name.localeCompare(b.name)
}

/** The shared frame: caption, column group, header. Rows are the children, and
 * the skeleton passes placeholder rows through the same shell so the header
 * does not appear and disappear. */
function TableShell({ children }: { children: ReactNode }) {
  return (
    <div className="overflow-x-auto rounded-xl border border-border bg-card shadow-sm">
      <table className="w-full min-w-[54rem] table-fixed border-collapse text-sm">
        <caption className="sr-only">
          Deployments, newest first: name, repo, ref, commit, state, URL, and when
          each was last updated.
        </caption>
        <colgroup>
          {COL_WIDTHS.map((width, i) => (
            <col key={i} style={{ width }} />
          ))}
        </colgroup>
        <thead>
          <tr className="border-b border-border text-left">
            {COLUMNS.map((label) => (
              <th
                key={label}
                scope="col"
                className="px-3 py-2.5 text-xs font-medium text-muted-foreground"
              >
                {label}
              </th>
            ))}
          </tr>
        </thead>
        <tbody>{children}</tbody>
      </table>
    </div>
  )
}

function DeploymentRow({ d }: { d: Deployment }) {
  const navigate = useNavigate()
  const open = () => {
    void navigate({ to: '/d/$name', params: { name: d.name } })
  }

  return (
    <tr
      onClick={open}
      className="cursor-pointer border-b border-border/60 transition-colors last:border-b-0 hover:bg-muted/40"
    >
      <td className="px-3 py-3">
        {/* A real link, so Tab and Enter reach the detail screen. The row's
            onClick is an extra mouse affordance, not the only way in. */}
        <Link
          to="/d/$name"
          params={{ name: d.name }}
          onClick={(e) => e.stopPropagation()}
          className="block truncate font-medium text-foreground underline-offset-4 hover:underline"
        >
          {d.name}
        </Link>
      </td>
      <td className="px-3 py-3">
        <span className="block truncate text-muted-foreground">{d.repo}</span>
      </td>
      <td className="px-3 py-3">
        {d.ref === '' ? (
          <span className="text-muted-foreground">pinned</span>
        ) : (
          <span className="block truncate font-mono text-xs">{d.ref}</span>
        )}
      </td>
      <td className="px-3 py-3">
        <span className="font-mono text-xs tabular">{shortCommit(d.commit)}</span>
      </td>
      <td className="px-3 py-3">
        <StateBadge state={d.state} />
        {/* The failure belongs in the row: a user scanning the list should not
            have to open a deployment to learn why it failed. */}
        {d.state === 'failed' && d.error !== '' && (
          <p className="mt-1 text-xs text-muted-foreground">{d.error}</p>
        )}
      </td>
      <td className="px-3 py-3">
        {d.url === '' ? (
          <span className="text-xs text-muted-foreground">—</span>
        ) : (
          <a
            href={d.url}
            target="_blank"
            rel="noreferrer"
            aria-label={`Open ${d.url}`}
            title={d.url}
            onClick={(e) => e.stopPropagation()}
            className="block truncate font-mono text-xs text-primary underline-offset-4 hover:underline"
          >
            {stripScheme(d.url)}
          </a>
        )}
        {/* A temporary deployment's deadline belongs in the row: a user scanning
            the list should see which rows will expire without opening each one.
            It rides inside the URL cell so the fixed column widths do not move. */}
        {d.temporary && (
          <p
            className="mt-1 text-xs text-muted-foreground"
            title={d.expires_at === '' ? undefined : d.expires_at}
          >
            {expiresIn(d.expires_at)}
          </p>
        )}
      </td>
      <td className="px-3 py-3">
        <span className="text-xs text-muted-foreground tabular">{age(d.updated_at)}</span>
      </td>
    </tr>
  )
}

/** Placeholder rows for the first load. They render inside the same shell as
 * the real table, so the page does not jump when the data arrives. */
function SkeletonTable() {
  return (
    <TableShell>
      {Array.from({ length: 4 }).map((_, row) => (
        <tr key={row} className="border-b border-border/60 last:border-b-0">
          {COLUMNS.map((label) => (
            <td key={label} className="px-3 py-3">
              <span
                aria-hidden="true"
                className="block h-4 w-3/4 animate-pulse rounded bg-muted"
              />
            </td>
          ))}
        </tr>
      ))}
    </TableShell>
  )
}

/** An empty table communicates nothing, so the empty state explains the tool. */
function EmptyState() {
  return (
    <div className="flex flex-col items-center gap-5 rounded-xl border border-dashed border-border bg-card px-6 py-16 text-center">
      <div className="max-w-md space-y-1">
        <h2 className="text-base font-medium">No deployments yet</h2>
        <p className="text-sm text-muted-foreground">
          Point taildeploy at a repository and a branch. It builds it, runs it, and
          publishes it on your tailnet at its own address.
        </p>
      </div>
      <Button asChild>
        <Link to="/new">New deployment</Link>
      </Button>
    </div>
  )
}

export function Deployments() {
  const query = useDeployments()

  const rows = useMemo(() => [...(query.data ?? [])].sort(byNewest), [query.data])

  const hasData = query.data !== undefined
  const isEmpty = hasData && query.data.length === 0

  return (
    <div className="space-y-4">
      <div className="flex items-center justify-between gap-4">
        <h1 className="text-xl font-semibold tracking-tight">Deployments</h1>
        <Button asChild>
          <Link to="/new">New deployment</Link>
        </Button>
      </div>

      {/* Shown above any data that is already on screen: a failed poll must not
          throw away a list the user is reading. */}
      {query.isError && (
        <Alert variant="destructive">
          <AlertTitle>Could not load deployments</AlertTitle>
          <AlertDescription className="flex flex-col gap-3">
            <span>{errorMessage(query.error)}</span>
            <Button
              variant="outline"
              size="sm"
              className="self-start"
              onClick={() => {
                void query.refetch()
              }}
            >
              Retry
            </Button>
          </AlertDescription>
        </Alert>
      )}

      {query.isPending ? (
        <SkeletonTable />
      ) : isEmpty ? (
        <EmptyState />
      ) : hasData ? (
        <TableShell>
          {rows.map((d) => (
            <DeploymentRow key={d.name} d={d} />
          ))}
        </TableShell>
      ) : null}
    </div>
  )
}

export const indexRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: '/',
  component: Deployments,
})
