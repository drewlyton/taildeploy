import { useMemo } from 'react'
import type { ReactNode } from 'react'
import { Link, createRoute, useNavigate } from '@tanstack/react-router'
import type { Deployment } from '../api/types'
import { useDeployments } from '../api/queries'
import { errorMessage } from '../api/client'
import { StateBadge } from '../components/StateBadge'
import { Alert, AlertDescription, AlertTitle } from '../components/ui/alert'
import { Badge } from '../components/ui/badge'
import { Button, buttonVariants } from '../components/ui/button'
import {
  Card,
  CardContent,
  CardDescription,
  CardFooter,
  CardHeader,
  CardTitle,
} from '../components/ui/card'
import { Skeleton } from '../components/ui/skeleton'
import { age, expiresIn, shortCommit, stripScheme } from '../lib/format'
import { rootRoute } from './__root'

/*
 * The sites list. See docs/06-ui.md.
 *
 * Two properties drive the shape here. First, the URL is the object of value,
 * so it gets its own link on the card and opens in a new tab without the
 * card's click swallowing it. Second, the list is polled every 10s, so the
 * order is stable and the URL line is always present: a refresh must not move
 * a card.
 */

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

/** The grid: one column on narrow screens, two from `lg`. The same shell wraps
 * the skeleton, so the page does not jump when the data arrives. */
function CardList({ children }: { children: ReactNode }) {
  return (
    <ul
      aria-label="Sites, newest first"
      className="grid list-none grid-cols-1 gap-4 lg:grid-cols-2"
    >
      {children}
    </ul>
  )
}

function SiteCard({ d }: { d: Deployment }) {
  const navigate = useNavigate()
  const open = () => {
    void navigate({ to: '/d/$name', params: { name: d.name } })
  }

  // When the site tracks no branch it is pinned to a commit, and the
  // commit is what the branch line shows.
  const hasRef = d.ref !== ''

  return (
    <Card
      onClick={open}
      className="h-full cursor-pointer gap-3 transition-colors hover:bg-muted/40"
    >
      <CardHeader>
        {/* A real link, so Tab and Enter reach the detail screen. The card's
            onClick is an extra mouse affordance, not the only way in. */}
        <CardTitle className="min-w-0">
          <Link
            to="/d/$name"
            params={{ name: d.name }}
            onClick={(e) => e.stopPropagation()}
            className="block truncate text-foreground underline-offset-4 hover:underline"
          >
            {d.name}
          </Link>
        </CardTitle>
        {/* The branch, or the commit when the site is pinned to one, so this
            line is never blank. */}
        <CardDescription className="truncate font-mono text-xs">
          {hasRef ? d.ref : shortCommit(d.commit)}
        </CardDescription>
      </CardHeader>

      <CardContent className="flex flex-col gap-3">
        <div className="flex flex-wrap items-center gap-2">
          <Badge variant="outline" className="max-w-full">
            <span className="truncate">{d.repo}</span>
          </Badge>
          <StateBadge state={d.state} />
          {/* The commit rides as a badge when the line above shows a branch,
              so the detail is on the card without duplicating it. */}
          {hasRef && (
            <Badge variant="outline" className="font-mono tabular">
              {shortCommit(d.commit)}
            </Badge>
          )}
        </div>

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

        {/* The failure belongs on the card: a user scanning the list should
            not have to open a site to learn why it failed. */}
        {d.state === 'failed' && d.error !== '' && (
          <p className="line-clamp-3 text-xs break-words text-muted-foreground">{d.error}</p>
        )}

        {/* A temporary site's deadline belongs on the card: a user scanning
            the list should see which sites will expire without opening each
            one. */}
        {d.temporary && (
          <p
            className="text-xs text-muted-foreground"
            title={d.expires_at === '' ? undefined : d.expires_at}
          >
            {expiresIn(d.expires_at)}
          </p>
        )}
      </CardContent>

      <CardFooter className="mt-auto text-xs text-muted-foreground">
        <span className="tabular">Updated {age(d.updated_at)}</span>
      </CardFooter>
    </Card>
  )
}

/** Placeholder cards for the first load. They render in the same grid, with
 * the same card frame, so the page does not jump when the data arrives. */
function SkeletonCards() {
  return (
    <CardList>
      {Array.from({ length: 4 }).map((_, i) => (
        <li key={i}>
          <Card className="h-full gap-3">
            <CardHeader>
              <Skeleton className="h-5 w-1/2" />
              <Skeleton className="h-3 w-1/3" />
            </CardHeader>
            <CardContent className="flex flex-col gap-3">
              <div className="flex flex-wrap items-center gap-2">
                <Skeleton className="h-5 w-28" />
                <Skeleton className="h-5 w-20" />
              </div>
              <Skeleton className="h-3 w-2/3" />
            </CardContent>
            <CardFooter className="mt-auto">
              <Skeleton className="h-3 w-16" />
            </CardFooter>
          </Card>
        </li>
      ))}
    </CardList>
  )
}

/** An empty list communicates nothing, so the empty state explains the tool. */
function EmptyState() {
  return (
    <div className="flex flex-col items-center gap-5 rounded-xl border border-dashed border-border bg-card px-6 py-16 text-center">
      <div className="max-w-md space-y-1">
        <h2 className="text-base font-medium">No sites yet</h2>
        <p className="text-sm text-muted-foreground">
          Point tailsite at a repository and a branch. It builds it, runs it, and
          publishes it on your tailnet at its own address.
        </p>
      </div>
      <Link to="/new" className={buttonVariants()}>
        New site
      </Link>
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
        <h1 className="text-xl font-semibold tracking-tight">Sites</h1>
        {/* A link that looks like a button. Base UI's Button would apply
            role="button" to the anchor and take the link role away from it, so
            the anchor carries the button's classes instead. */}
        <Link to="/new" className={buttonVariants()}>
          New site
        </Link>
      </div>

      {/* Shown above any data that is already on screen: a failed poll must not
          throw away a list the user is reading. */}
      {query.isError && (
        <Alert variant="destructive">
          <AlertTitle>Could not load sites</AlertTitle>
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
        <SkeletonCards />
      ) : isEmpty ? (
        <EmptyState />
      ) : hasData ? (
        <CardList>
          {rows.map((d) => (
            <li key={d.name}>
              <SiteCard d={d} />
            </li>
          ))}
        </CardList>
      ) : null}
    </div>
  )
}

export const indexRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: '/',
  component: Deployments,
})
