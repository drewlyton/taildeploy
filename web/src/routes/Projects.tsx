import { Link, createRoute, redirect } from '@tanstack/react-router'
import { SettingsIcon } from 'lucide-react'
import { rootRoute } from './__root'
import { errorMessage } from '../api/client'
import { useProjectList } from '../api/queries'
import type { Project } from '../api/types'
import { Alert, AlertDescription, AlertTitle } from '../components/ui/alert'
import { Button, buttonVariants } from '../components/ui/button'
import { Card, CardAction, CardHeader, CardTitle } from '../components/ui/card'
import { Skeleton } from '../components/ui/skeleton'

/*
 * The projects list, and the home screen (`/`). See docs/06-ui.md.
 *
 * A project is the top-level primitive a deployment is created from. The card
 * is deliberately spare: a name and one way out, **Configure**, into
 * `/projects/$name/edit`. The overrides a project declares -- its build, run,
 * and lifecycle defaults -- are configuration, so they live on the editor
 * rather than on every row of the list.
 *
 * The name still opens the project's own screen (its deployments), which keeps
 * the list navigable from itself; the sidebar carries the same entry.
 */

function ProjectCard({ project }: { project: Project }) {
  return (
    <Card className="gap-0">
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
      </CardHeader>
    </Card>
  )
}

/** Placeholder cards in the same shape as the loaded ones, so the page does not
 * jump when the entries arrive. */
function SkeletonCards() {
  return (
    <ul className="flex list-none flex-col gap-4">
      {Array.from({ length: 3 }).map((_, i) => (
        <li key={i}>
          <Card className="gap-0">
            <CardHeader>
              <Skeleton className="h-5 w-40" />
              <CardAction>
                <Skeleton className="h-7 w-28" />
              </CardAction>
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
        New project
      </Link>
    </div>
  )
}

export function Projects() {
  const { projects, isPending, isError, error, refetch } = useProjectList()

  const isEmpty = !isPending && !isError && projects.length === 0

  return (
    <div className="space-y-4">
      <div className="flex items-center justify-between gap-4">
        <h1 className="text-xl font-semibold tracking-tight">Projects</h1>
        <Link to="/projects/new" className={buttonVariants()}>
          New project
        </Link>
      </div>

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
      ) : projects.length > 0 ? (
        <ul className="flex list-none flex-col gap-4">
          {projects.map((project) => (
            <li key={project.name}>
              <ProjectCard project={project} />
            </li>
          ))}
        </ul>
      ) : null}
    </div>
  )
}

export const indexRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: '/',
  component: Projects,
})

/**
 * `/projects` was the list's URL before it became the home route. The project
 * screens still live beneath it (`/projects/new`, `/projects/$name`), so the
 * bare path redirects to the list rather than answering 404.
 */
export const projectsRedirectRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: '/projects',
  beforeLoad: () => {
    throw redirect({ to: '/' })
  },
})
