import { useState } from 'react'
import type { ReactNode } from 'react'
import { Link, createRoute, redirect } from '@tanstack/react-router'
import { useMutation, useQueryClient } from '@tanstack/react-query'
import { rootRoute } from './__root'
import { api, errorMessage } from '../api/client'
import { useProjectList } from '../api/queries'
import type { Project } from '../api/types'
import { ConfirmDialog } from '../components/ConfirmDialog'
import { toast } from '../components/ui/toast'
import { Alert, AlertDescription, AlertTitle } from '../components/ui/alert'
import { Badge } from '../components/ui/badge'
import { Button, buttonVariants } from '../components/ui/button'
import {
  Card,
  CardAction,
  CardContent,
  CardHeader,
  CardTitle,
} from '../components/ui/card'
import { Skeleton } from '../components/ui/skeleton'
import { argvLine } from '../lib/format'

/*
 * The projects list, and the home screen (`/`). See docs/06-ui.md.
 *
 * A project is the top-level primitive a deployment is created from, so this
 * screen shows the effective picture -- what a create would inherit -- rather
 * than the raw entry: each build/run field the project declares, and the
 * lifecycle constants where it declares none. The card is not one link: the
 * name opens the project's own screen (its deployments), and **Edit** is a
 * separate link to the editor. Delete is a real button.
 */

/** How a stored lifecycle pointer reads: the constant it inherits, or the
 * explicit value pinned over it. */
function triLabel(value: boolean | undefined, constant: boolean): string {
  if (value === undefined) return `inherit (${constant ? 'on' : 'off'})`
  return value ? 'on' : 'off'
}

/** A field the project does not declare, so it falls back to the host default
 * or the lifecycle constant. */
function Inherit({ text }: { text: string }) {
  return <span className="text-muted-foreground">{text}</span>
}

function Field({ label, children }: { label: string; children: ReactNode }) {
  return (
    <div className="flex min-w-0 flex-col gap-1">
      <dt className="text-xs font-medium tracking-wide text-muted-foreground uppercase">
        {label}
      </dt>
      <dd className="text-sm">{children}</dd>
    </div>
  )
}

/** The commands are argv arrays, so they print space-separated; the enclosing
 * <code> keeps the shape clear. */
function Argv({ parts }: { parts: string[] }) {
  return <code className="font-mono text-xs break-all">{argvLine(parts)}</code>
}

function Overrides({ project }: { project: Project }) {
  const env = Object.entries(project.run?.env ?? {})
  const temporary = project.temporary ?? false

  return (
    <dl className="grid grid-cols-1 gap-x-6 gap-y-3 sm:grid-cols-2">
      <Field label="Build before">
        {project.build?.before ? (
          <Argv parts={project.build.before} />
        ) : (
          <Inherit text="host default" />
        )}
      </Field>
      <Field label="Build command">
        {project.build?.command ? (
          <Argv parts={project.build.command} />
        ) : (
          <Inherit text="host default" />
        )}
      </Field>
      <Field label="Start command">
        {project.run?.command ? (
          <Argv parts={project.run.command} />
        ) : (
          <Inherit text="host default" />
        )}
      </Field>
      <Field label="Ports">
        {project.run?.ports ? (
          <span className="tabular">{project.run.ports}</span>
        ) : (
          <Inherit text="host default" />
        )}
      </Field>
      <Field label="Health path">
        {project.run?.health ? (
          <code className="font-mono text-xs break-all">{project.run.health}</code>
        ) : (
          <Inherit text="host default" />
        )}
      </Field>
      <Field label="Environment">
        {env.length > 0 ? (
          <div className="flex flex-wrap gap-1">
            {env.map(([key, value]) => (
              <Badge key={key} variant="outline" className="max-w-full font-mono">
                <span className="truncate">
                  {key}={value}
                </span>
              </Badge>
            ))}
          </div>
        ) : (
          <Inherit text="host default" />
        )}
      </Field>
      <Field label="Ephemeral node">
        <span>{triLabel(project.ephemeral, true)}</span>
      </Field>
      <Field label="Temporary">
        <span>{triLabel(project.temporary, false)}</span>
      </Field>
      <Field label="Expires after">
        {temporary ? (
          <span className="tabular">
            {project.ttl_days ? `${project.ttl_days} days` : '7 days (default)'}
          </span>
        ) : (
          <Inherit text="not temporary" />
        )}
      </Field>
    </dl>
  )
}

function ProjectCard({
  project,
  onDelete,
}: {
  project: Project
  onDelete: () => void
}) {
  return (
    <Card className="gap-4">
      <CardHeader>
        <CardTitle className="min-w-0">
          {/* The name is the way to the project's own screen; the sidebar has
              the same entry, and this keeps the list navigable from itself. */}
          <Link
            to="/projects/$name"
            params={{ name: project.name }}
            className="block truncate transition-colors hover:text-muted-foreground"
          >
            {project.name}
          </Link>
        </CardTitle>
        <CardAction className="flex items-center gap-2">
          <Link
            to="/projects/$name/edit"
            params={{ name: project.name }}
            aria-label={`Edit ${project.name}`}
            className={buttonVariants({ variant: 'outline', size: 'sm' })}
          >
            Edit
          </Link>
          <Button
            type="button"
            variant="destructive"
            size="sm"
            aria-label={`Delete ${project.name}`}
            onClick={onDelete}
          >
            Delete
          </Button>
        </CardAction>
      </CardHeader>
      <CardContent className="flex flex-col gap-4">
        <div className="flex min-w-0 flex-col gap-1">
          <span className="text-xs font-medium tracking-wide text-muted-foreground uppercase">
            Source
          </span>
          <code
            className="font-mono text-xs break-all text-muted-foreground"
            title={project.url}
          >
            {project.url}
          </code>
        </div>
        <Overrides project={project} />
      </CardContent>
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
          <Card className="gap-4">
            <CardHeader>
              <Skeleton className="h-5 w-40" />
              <CardAction className="flex items-center gap-2">
                <Skeleton className="h-7 w-14" />
                <Skeleton className="h-7 w-16" />
              </CardAction>
            </CardHeader>
            <CardContent className="flex flex-col gap-4">
              <Skeleton className="h-3 w-2/3" />
              <div className="grid grid-cols-1 gap-x-6 gap-y-3 sm:grid-cols-2">
                <Skeleton className="h-8 w-full" />
                <Skeleton className="h-8 w-full" />
                <Skeleton className="h-8 w-full" />
                <Skeleton className="h-8 w-full" />
              </div>
            </CardContent>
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
  const queryClient = useQueryClient()
  const { projects, isPending, isError, error, refetch } = useProjectList()
  const [pendingDelete, setPendingDelete] = useState<string | null>(null)

  const remove = useMutation({
    mutationFn: (name: string) => api.removeProject(name),
    onSuccess: (_removed, name) => {
      void queryClient.invalidateQueries({ queryKey: ['projects'] })
      // The entry is gone, so it must not stay readable in the cache: a project
      // created later under the same name would mount its edit form from the
      // deleted entry, and the form seeds its fields on mount, so a save would
      // put the old entry back over the new one. Remove rather than invalidate
      // -- an invalidate still refetches, which answers 404 and surfaces as a
      // load error for a row the user just deleted.
      queryClient.removeQueries({ queryKey: ['project', name] })
      toast.add({
        title: 'Project deleted',
        description: `${name} was removed. Deployments already created from it keep running.`,
        type: 'success',
      })
    },
  })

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

      {remove.isError && (
        <Alert variant="destructive">
          <AlertTitle>Could not delete the project</AlertTitle>
          <AlertDescription>{errorMessage(remove.error)}</AlertDescription>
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
              <ProjectCard
                project={project}
                onDelete={() => setPendingDelete(project.name)}
              />
            </li>
          ))}
        </ul>
      ) : null}

      <ConfirmDialog
        open={pendingDelete !== null}
        onOpenChange={(open) => {
          if (!open) setPendingDelete(null)
        }}
        title="Delete project"
        description={
          <>
            Delete <strong>{pendingDelete}</strong>? Deployments already created
            from it keep running and keep being polled, because each one carries
            the source it was built from. The project is only the recipe a new
            deployment is created from.
          </>
        }
        confirmLabel="Delete"
        onConfirm={() => {
          if (pendingDelete !== null) {
            remove.mutate(pendingDelete, {
              onSettled: () => setPendingDelete(null),
            })
          }
        }}
        pending={remove.isPending}
      />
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
