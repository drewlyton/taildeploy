import { Link } from '@tanstack/react-router'
import { ExternalLinkIcon } from 'lucide-react'
import type { Deployment } from '../api/types'
import { StateBadge } from './StateBadge'
import { Badge } from './ui/badge'
import { buttonVariants } from './ui/button'
import {
  Card,
  CardAction,
  CardContent,
  CardFooter,
  CardHeader,
  CardTitle,
} from './ui/card'
import { Skeleton } from './ui/skeleton'
import { age, expiresIn, shortCommit, stripScheme } from '../lib/format'

/*
 * The deployment card and its grid. See docs/06-ui.md.
 *
 * Two properties drive the shape here. First, a card is exactly two links: the
 * block above the rule opens the deployment's own screen, and the strip below
 * it -- the one the URL lives in -- opens the deployed URL in a new tab.
 * Second, the list is polled, so the order is stable and every line of a card is
 * always present: a refresh must not move a card.
 *
 * This module is shared by the two screens that render a list of deployments --
 * "All deployments" (`/deployments`) and a project's own screen
 * (`/projects/$name`) -- so the card reads the same wherever a deployment
 * appears.
 */

/** Newest first by creation time, falling back to the last update, with the
 * name as a stable tie-break so equal timestamps never reorder on a poll. */
export function byNewest(a: Deployment, b: Deployment): number {
  const at = Date.parse(a.created_at !== '' ? a.created_at : a.updated_at)
  const bt = Date.parse(b.created_at !== '' ? b.created_at : b.updated_at)
  const av = Number.isNaN(at) ? 0 : at
  const bv = Number.isNaN(bt) ? 0 : bt
  if (av !== bv) return bv - av
  return a.name.localeCompare(b.name)
}

export function DeploymentCard({ d }: { d: Deployment }) {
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

/** The grid: one column on narrow screens, two from `lg`. The same shell wraps
 * the skeleton, so the page does not jump when the data arrives. */
export function DeploymentCardGrid({
  deployments,
  label = 'Deployments, newest first',
}: {
  deployments: Deployment[]
  label?: string
}) {
  return (
    <ul
      aria-label={label}
      className="grid list-none grid-cols-1 gap-4 lg:grid-cols-2"
    >
      {deployments.map((d) => (
        <li key={d.name}>
          <DeploymentCard d={d} />
        </li>
      ))}
    </ul>
  )
}

/** Placeholder cards for the first load. They render in the same grid, with
 * the same card frame, so the page does not jump when the data arrives. */
export function DeploymentCardsSkeleton({ count = 4 }: { count?: number }) {
  return (
    <ul
      aria-hidden="true"
      className="grid list-none grid-cols-1 gap-4 lg:grid-cols-2"
    >
      {Array.from({ length: count }).map((_, i) => (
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
    </ul>
  )
}
