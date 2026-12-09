import { useMemo, useState } from 'react'
import { Link, createRoute } from '@tanstack/react-router'
import Fuse from 'fuse.js'
import { PlusIcon, SearchIcon, SettingsIcon } from 'lucide-react'
import { rootRoute } from './__root'
import { errorMessage } from '../api/client'
import { useProjectList } from '../api/queries'
import type { Project } from '../api/types'
import { Alert, AlertDescription, AlertTitle } from '../components/ui/alert'
import { Button, buttonVariants } from '../components/ui/button'
import {
  Card,
  CardAction,
  CardDescription,
  CardHeader,
  CardTitle,
} from '../components/ui/card'
import { Input } from '../components/ui/input'
import { Skeleton } from '../components/ui/skeleton'
import { shortSource } from '../lib/format'

/*
 * The projects list, at `/projects`. See docs/06-ui.md.
 *
 * A project is the top-level primitive a deployment is created from. The card
 * is deliberately spare: a name, the source it points at, and one way out,
 * **Configure**, into `/projects/$name/edit`. The overrides a project declares
 * -- its build, run, and lifecycle defaults -- are configuration, so they live
 * on the editor rather than on every row of the list.
 *
 * The name still opens the project's own screen (its deployments), which keeps
 * the list navigable from itself; the sidebar carries the same entry.
 *
 * Searching is client-side over the one list `useProjectList` already loads;
 * the list is small and already fetched whole, so a server-side query would add
 * a contract to the API and a second source of truth for the same rows. See the
 * same choice on the deployments list (`Deployments.tsx`).
 */

/** How the search reads a project: its name. */
const searchKeys: Array<keyof Project> = ['name']

/** Search over a list of projects (results come back in relevance order).
 * Kept in one place so the options are not re-decided at the call site. */
function makeFuse(list: Project[]) {
  return new Fuse(list, {
    keys: searchKeys,
    threshold: 0.3,
    ignoreLocation: true,
  })
}

function ProjectCard({ project }: { project: Project }) {
  return (
    <Card className="h-full gap-0">
      <CardHeader>
        <CardTitle className="min-w-0">
          <Link
            to="/projects/$name"
            params={{ name: project.name }}
            className="block truncate transition-colors hover:text-muted-foreground"
          >
            {project.name}
          </Link>
        </CardTitle>
        <CardAction>
          <Link
            to="/projects/$name/edit"
            params={{ name: project.name }}
            aria-label={`Configure ${project.name}`}
            className={buttonVariants({ variant: 'secondary', size: 'sm' })}
          >
            <SettingsIcon />
            Configure
          </Link>
        </CardAction>
        {/* The source, shortened to `<owner>/<repo>`, sits below the name in the
            registry's description slot. The full clone URL is the title, so the
            whole thing is still one hover away. */}
        <CardDescription className="min-w-0">
          <span
            className="block truncate font-mono text-xs"
            title={project.url}
          >
            {shortSource(project.url)}
          </span>
        </CardDescription>
      </CardHeader>
    </Card>
  )
}

/** Placeholder cards in the same shape and grid as the loaded ones, so the page
 * does not jump when the entries arrive. */
function SkeletonCards() {
  return (
    <ul
      aria-hidden="true"
      className="grid list-none grid-cols-1 gap-4 lg:grid-cols-2"
    >
      {Array.from({ length: 4 }).map((_, i) => (
        <li key={i}>
          <Card className="h-full gap-0">
            <CardHeader>
              <Skeleton className="h-5 w-40" />
              <CardAction>
                <Skeleton className="h-7 w-28" />
              </CardAction>
              <Skeleton className="h-4 w-32" />
            </CardHeader>
          </Card>
        </li>
      ))}
    </ul>
  )
}

/** An empty list communicates nothing, so the empty state says what a project
 * is and how to make one. */
function EmptyState() {
  return (
    <div className="flex flex-col items-center gap-5 rounded-xl border border-dashed border-border bg-card px-6 py-16 text-center">
      <div className="max-w-md space-y-1">
        <h2 className="text-base font-medium">No projects yet</h2>
        <p className="text-sm text-muted-foreground">
          A project is the top-level primitive a deployment is created from: a
          name, a source URL, and the build, run, and lifecycle defaults that
          make that source deployable. Add one, then create deployments from it.
        </p>
      </div>
      <Link to="/projects/new" className={buttonVariants()}>
        <PlusIcon />
        Add project
      </Link>
    </div>
  )
}

/** A search that matches nothing is not an empty tool, so it says so and offers
 * to drop the search rather than showing the first-run copy. */
function NoMatches({ onClear }: { onClear: () => void }) {
  return (
    <div className="flex flex-col items-center gap-4 rounded-xl border border-dashed border-border bg-card px-6 py-16 text-center">
      <div className="max-w-md space-y-1">
        <h2 className="text-base font-medium">No projects match</h2>
        <p className="text-sm text-muted-foreground">
          No project matches the current search.
        </p>
      </div>
      <Button type="button" variant="outline" onClick={onClear}>
        Clear search
      </Button>
    </div>
  )
}

export function Projects() {
  const { projects, isPending, isError, error, refetch } = useProjectList()

  const [search, setSearch] = useState('')
  const term = search.trim()

  // With no search the order is the server's (name order); with a search the
  // relevance order is what the user asked for.
  const rows = useMemo(() => {
    if (term === '') return projects
    return makeFuse(projects)
      .search(term)
      .map((result) => result.item)
  }, [projects, term])

  const isEmpty = !isPending && !isError && projects.length === 0
  const noMatches = !isPending && !isError && !isEmpty && rows.length === 0

  return (
    <div className="space-y-4">
      <div className="flex items-center justify-between gap-4">
        <h1 className="text-xl font-semibold tracking-tight">Projects</h1>
        <Link to="/projects/new" className={buttonVariants()}>
          <PlusIcon />
          Add project
        </Link>
      </div>

      {/* Search by name, filling the row. Hidden while the list is empty: a box
          that can only ever match nothing is noise. */}
      {!isPending && projects.length > 0 && (
        <div className="relative">
          <SearchIcon className="pointer-events-none absolute top-1/2 left-2.5 size-4 -translate-y-1/2 text-muted-foreground" />
          <Input
            id="project-search"
            type="search"
            aria-label="Search projects by name"
            placeholder="Search by name"
            autoComplete="off"
            spellCheck={false}
            className="pl-8"
            value={search}
            onChange={(e) => setSearch(e.target.value)}
          />
        </div>
      )}

      {/* Shown above any data already on screen: a failed poll must not throw
          away a list the user is reading. */}
      {isError && (
        <Alert variant="destructive">
          <AlertTitle>Could not load projects</AlertTitle>
          <AlertDescription className="flex flex-col gap-3">
            <span>{errorMessage(error)}</span>
            <Button
              variant="outline"
              size="sm"
              className="self-start"
              onClick={refetch}
            >
              Retry
            </Button>
          </AlertDescription>
        </Alert>
      )}

      {isPending ? (
        <SkeletonCards />
      ) : isEmpty ? (
        <EmptyState />
      ) : noMatches ? (
        <NoMatches onClear={() => setSearch('')} />
      ) : projects.length > 0 ? (
        <ul className="grid list-none grid-cols-1 gap-4 lg:grid-cols-2">
          {rows.map((project) => (
            <li key={project.name}>
              <ProjectCard project={project} />
            </li>
          ))}
        </ul>
      ) : null}
    </div>
  )
}

export const projectsRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: '/projects',
  component: Projects,
})
