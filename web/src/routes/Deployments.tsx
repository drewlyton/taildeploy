import { useMemo } from 'react'
import type { ReactNode } from 'react'
import { Link, createRoute } from '@tanstack/react-router'
import { ExternalLinkIcon } from 'lucide-react'
import type { Deployment } from '../api/types'
import { useDeployments } from '../api/queries'
import { errorMessage } from '../api/client'
import { StateBadge } from '../components/StateBadge'
import { Alert, AlertDescription, AlertTitle } from '../components/ui/alert'
import { Badge } from '../components/ui/badge'
import { Button, buttonVariants } from '../components/ui/button'
import {
  Card,
  CardAction,
  CardContent,
  CardFooter,
  CardHeader,
  CardTitle,
} from '../components/ui/card'
import { Skeleton } from '../components/ui/skeleton'
import { age, expiresIn, shortCommit, stripScheme } from '../lib/format'
import { rootRoute } from './__root'

/*
 * The deployments list. See docs/06-ui.md.
 *
 * Two properties drive the shape here. First, a card is exactly two links: the
 * block above the rule opens the deployment's own screen, and the strip below
 * it -- the one the URL lives in -- opens the deployed URL in a new tab.
 * Second, the list is polled every 10s, so the order is stable and every line
 * of a card is always present: a refresh must not move a card.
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
      aria-label="Deployments, newest first"
      className="grid list-none grid-cols-1 gap-4 lg:grid-cols-2"
    >
      {children}
    </ul>
  )
}

function DeploymentCard({ d }: { d: Deployment }) {
  // When the deployment tracks no branch it is pinned to a commit, and the
  // commit is what the branch line shows.
  const hasRef = d.ref !== ''

  return (
    <Card className="h-full gap-0 pt-0">
      {/* A card is exactly two links. This is the first: the deployment's own
          screen. The whole block is the link -- down to the rule, and its
          padding and the gap between its two parts included -- so no click
          lands in a dead strip. Nothing inside it is interactive, and its
          accessible name is the deployment name rather than every value
          printed in it. */}
      <Link
        to="/d/$name"
        params={{ name: d.name }}
        aria-label={d.name}
        className="flex flex-col gap-3 pt-(--card-spacing) pb-3 transition-colors hover:bg-muted/40"
      >
        <CardHeader>
          <CardTitle className="min-w-0">
            <span className="block truncate text-foreground">
              {d.name}
            </span>
          </CardTitle>
          {/* The state sits on the right of the title line, in the registry's
              own CardAction slot, so it hugs the top-right corner. */}
          <CardAction>
            <StateBadge state={d.state} />
          </CardAction>
        </CardHeader>

        <CardContent className="flex flex-col gap-3">
          <div className="flex flex-wrap items-center gap-2">
            <Badge variant="outline" className="max-w-full">
              <span className="truncate">{d.project}</span>
            </Badge>
            {/* The commit rides as a badge when the branch line below carries
                the ref, so the detail is on the card without duplicating it. */}
            {hasRef && (
              <Badge variant="outline" className="font-mono tabular">
                {shortCommit(d.commit)}
              </Badge>
            )}
          </div>

          {/* The failure belongs on the card: a user scanning the list should
              not have to open a deployment to learn why it failed. */}
          {d.state === 'failed' && d.error !== '' && (
            <p className="line-clamp-3 text-xs break-words text-muted-foreground">
              {d.error}
            </p>
          )}

          {/* What is running, and when it last changed: the branch (or the
              pinned commit) on the left, the age on the right. */}
          <div className="flex items-center justify-between gap-3">
            <span className="truncate font-mono text-xs">
              {hasRef ? d.ref : shortCommit(d.commit)}
            </span>
            <span className="shrink-0 text-xs text-muted-foreground tabular">
              Updated {age(d.updated_at)}
            </span>
          </div>

          {/* A temporary deployment's deadline belongs on the card: a user
              scanning the list should see which deployments will expire
              without opening each one. */}
          {d.temporary && (
            <p
              className="text-xs text-muted-foreground"
              title={d.expires_at === '' ? undefined : d.expires_at}
            >
              {expiresIn(d.expires_at)}
            </p>
          )}
        </CardContent>
      </Link>

      {/* The second link, below the rule: the whole strip opens the deployed
          URL in a new tab. The strip owns its own padding, so the space round
          the address is part of the target. The "Visit" chip inside it is a
          span, not a button: a button inside an anchor is not a thing, and the
          strip is already the interactive element. */}
      <CardFooter className="mt-auto items-center p-0">
        {d.url === '' ? (
          <span className="p-(--card-spacing) text-xs text-muted-foreground">—</span>
        ) : (
          <a
            href={d.url}
            target="_blank"
            rel="noreferrer"
            aria-label={`Visit ${d.url}`}
            className="flex w-full items-center justify-between gap-3 p-(--card-spacing) transition-colors hover:bg-muted/60"
          >
            <span
              className="min-w-0 truncate font-mono text-xs text-muted-foreground"
              title={d.url}
            >
              {stripScheme(d.url)}
            </span>
            <span
              className={buttonVariants({
                variant: 'outline',
                size: 'sm',
                className: 'shrink-0',
              })}
            >
              <ExternalLinkIcon />
              Visit
            </span>
          </a>
        )}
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
              <CardAction>
                <Skeleton className="h-5 w-16" />
              </CardAction>
            </CardHeader>
            <CardContent className="flex flex-col gap-3">
              <div className="flex flex-wrap items-center gap-2">
                <Skeleton className="h-5 w-28" />
                <Skeleton className="h-5 w-20" />
              </div>
              <div className="flex items-center justify-between gap-3">
                <Skeleton className="h-3 w-1/3" />
                <Skeleton className="h-3 w-20" />
              </div>
            </CardContent>
            <CardFooter className="mt-auto items-center justify-between gap-3">
              <Skeleton className="h-3 w-2/3" />
              <Skeleton className="h-6 w-20" />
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
        <h2 className="text-base font-medium">No deployments yet</h2>
        <p className="text-sm text-muted-foreground">
          Point taildeploy at a project and a branch. It builds it, runs it, and
          publishes it on your tailnet at its own address.
        </p>
      </div>
      <Link to="/new" className={buttonVariants()}>
        New deployment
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
        <h1 className="text-xl font-semibold tracking-tight">Deployments</h1>
        {/* A link that looks like a button. Base UI's Button would apply
            role="button" to the anchor and take the link role away from it, so
            the anchor carries the button's classes instead. */}
        <Link to="/new" className={buttonVariants()}>
          New deployment
        </Link>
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
        <SkeletonCards />
      ) : isEmpty ? (
        <EmptyState />
      ) : hasData ? (
        <CardList>
          {rows.map((d) => (
            <li key={d.name}>
              <DeploymentCard d={d} />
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
