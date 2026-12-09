import { useMemo, useState } from 'react'
import { createRoute, redirect } from '@tanstack/react-router'
import Fuse from 'fuse.js'
import { SearchIcon, PlusIcon } from 'lucide-react'
import type { Deployment } from '../api/types'
import { useDeployments } from '../api/queries'
import { errorMessage } from '../api/client'
import {
  DeploymentCardGrid,
  DeploymentCardsSkeleton,
  byNewest,
} from '../components/DeploymentCards'
import { NewDeploymentDialog } from '../components/NewDeploymentDialog'
import { Alert, AlertDescription, AlertTitle } from '../components/ui/alert'
import { Button } from '../components/ui/button'
import { Input } from '../components/ui/input'
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from '../components/ui/select'
import { rootRoute } from './__root'

/*
 * Deployments, at `/` (the home route), filterable by project and searchable by
 * name or branch. See docs/06-ui.md. This is the one place every deployment is
 * listed; a project's own screen renders the same cards cut to one project.
 *
 * Filtering and searching are client-side over the one `/api/deployments` list.
 * The list is small and already polled whole, so a server-side query would add
 * a contract to the API and a second source of truth for the same rows; fuse.js
 * over the list is what the search box needs and nothing more.
 */

/** How the search reads a deployment: its name and the branch it tracks (the
 * commit when it is pinned, but the branch field is what the user knows). */
const searchKeys: Array<keyof Deployment> = ['name', 'ref']

/** Search over a list of deployments, newest-agnostic (results come back in
 * relevance order). Kept in one place so the options are not re-decided at the
 * call site. */
function makeFuse(list: Deployment[]) {
  return new Fuse(list, {
    keys: searchKeys,
    threshold: 0.3,
    ignoreLocation: true,
  })
}

export function Deployments() {
  const query = useDeployments()

  const [search, setSearch] = useState('')
  const [project, setProject] = useState<string | null>(null)

  // Whether the create-deployment modal is open. The form is a dialog now, not
  // a route, so the screen that offers the button owns the open state.
  const [newOpen, setNewOpen] = useState(false)

  // The filter offers only the projects that actually have deployments: a
  // project with nothing deployed would be a filter that can only empty the
  // list, and the deployment is the object the screen is about.
  const projectNames = useMemo(() => {
    const names = new Set<string>()
    for (const d of query.data ?? []) {
      if (d.project !== '') names.add(d.project)
    }
    return [...names].sort((a, b) => a.localeCompare(b))
  }, [query.data])

  const term = search.trim()

  // Project filter first, then the search over what remains, so the two compose
  // the obvious way. With no search the order is stable (newest first); with a
  // search the relevance order is what the user asked for.
  const rows = useMemo(() => {
    const all = query.data ?? []
    const byProject =
      project === null ? all : all.filter((d) => d.project === project)
    if (term === '') return [...byProject].sort(byNewest)
    return makeFuse(byProject)
      .search(term)
      .map((result) => result.item)
  }, [query.data, project, term])

  const hasData = query.data !== undefined
  const isEmpty = hasData && query.data.length === 0
  const noMatches = hasData && !isEmpty && rows.length === 0

  const clearFilters = () => {
    setSearch('')
    setProject(null)
  }

  return (
    <div className="space-y-4">
      <div className="flex items-center justify-between gap-4">
        <h1 className="text-xl font-semibold tracking-tight">Deployments</h1>
        {/* The one primary action: it opens the create modal rather than
            navigating, so it is a real button. */}
        <Button type="button" onClick={() => setNewOpen(true)}>
          <PlusIcon />
          New deployment
        </Button>
      </div>

      {/* Project filter on the left, search filling the rest. On a narrow
          viewport the row stacks, filter first, which keeps the same reading
          order. */}
      <div className="flex flex-col gap-3 sm:flex-row sm:items-center">
        <Select
          value={project}
          disabled={query.isPending}
          onValueChange={(value) => setProject(value)}
        >
          <SelectTrigger
            id="deployment-project"
            className="w-full sm:w-52"
            aria-label="Filter by project"
          >
            <SelectValue>
              {(value) => (value === null ? 'All projects' : String(value))}
            </SelectValue>
          </SelectTrigger>
          <SelectContent>
            {/* A null value is Base UI's empty value, so it cannot collide with
                a project literally named "all". */}
            <SelectItem value={null}>All projects</SelectItem>
            {projectNames.map((name) => (
              <SelectItem key={name} value={name}>
                {name}
              </SelectItem>
            ))}
          </SelectContent>
        </Select>
        <div className="relative flex-1">
          <SearchIcon className="pointer-events-none absolute top-1/2 left-2.5 size-4 -translate-y-1/2 text-muted-foreground" />
          <Input
            id="deployment-search"
            type="search"
            aria-label="Search deployments by name or branch"
            placeholder="Search by name or branch"
            autoComplete="off"
            spellCheck={false}
            className="pl-8"
            value={search}
            onChange={(e) => setSearch(e.target.value)}
          />
        </div>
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
        <DeploymentCardsSkeleton />
      ) : isEmpty ? (
        <EmptyState onNew={() => setNewOpen(true)} />
      ) : noMatches ? (
        <NoMatches onClear={clearFilters} />
      ) : hasData ? (
        <DeploymentCardGrid deployments={rows} />
      ) : null}

      <NewDeploymentDialog open={newOpen} onOpenChange={setNewOpen} />
    </div>
  )
}

/** An empty list communicates nothing, so the empty state explains the tool. */
function EmptyState({ onNew }: { onNew: () => void }) {
  return (
    <div className="flex flex-col items-center gap-5 rounded-xl border border-dashed border-border bg-card px-6 py-16 text-center">
      <div className="max-w-md space-y-1">
        <h2 className="text-base font-medium">No deployments yet</h2>
        <p className="text-sm text-muted-foreground">
          Point taildeploy at a project and a branch. It builds it, runs it, and
          publishes it on your tailnet at its own address.
        </p>
      </div>
      <Button type="button" onClick={onNew}>
        <PlusIcon />
        New deployment
      </Button>
    </div>
  )
}

/** A filter that matches nothing is not an empty tool, so it says so and
 * offers to drop the filter rather than showing the first-run copy. */
function NoMatches({ onClear }: { onClear: () => void }) {
  return (
    <div className="flex flex-col items-center gap-4 rounded-xl border border-dashed border-border bg-card px-6 py-16 text-center">
      <div className="max-w-md space-y-1">
        <h2 className="text-base font-medium">No deployments match</h2>
        <p className="text-sm text-muted-foreground">
          No deployment matches the current search and project filter.
        </p>
      </div>
      <Button type="button" variant="outline" onClick={onClear}>
        Clear filters
      </Button>
    </div>
  )
}

export const indexRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: '/',
  component: Deployments,
})

/**
 * `/deployments` was the list's URL before it became the home route. Nothing
 * links here any more, but the URL was live, so it redirects rather than 404s.
 */
export const deploymentsRedirectRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: '/deployments',
  beforeLoad: () => {
    throw redirect({ to: '/' })
  },
})
