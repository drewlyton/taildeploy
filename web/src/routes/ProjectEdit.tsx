import { Link, createRoute } from '@tanstack/react-router'
import { rootRoute } from './__root'
import { ApiFailure, errorMessage } from '../api/client'
import { useProject } from '../api/queries'
import { ProjectForm } from '../components/ProjectForm'
import { Alert, AlertDescription, AlertTitle } from '../components/ui/alert'
import { Button, buttonVariants } from '../components/ui/button'
import { Card, CardContent, CardHeader } from '../components/ui/card'
import { Skeleton } from '../components/ui/skeleton'

/**
 * The edit route, `/projects/$name/edit`, reached from a project's **Configure**
 * button. It does not render the form until the entry has loaded, because `PUT`
 * is a whole-entry replacement: seeding the form from an empty placeholder and
 * saving would silently wipe every override the project declares.
 */
export function ProjectEdit() {
  const { name } = projectEditRoute.useParams()
  const query = useProject(name)

  return (
    <div className="mx-auto flex w-full max-w-2xl flex-col gap-4">
      <Link
        to="/projects/$name"
        params={{ name }}
        className="w-fit text-sm text-muted-foreground transition-colors hover:text-foreground"
      >
        ← {name}
      </Link>
      {query.isPending ? (
        <FormSkeleton />
      ) : query.data !== undefined ? (
        // Keyed by name so that navigating between two entries remounts the
        // form: its fields are seeded from `initial` on mount, so without this
        // the second project would open on the first one's values.
        <ProjectForm key={query.data.name} mode="edit" initial={query.data} />
      ) : (
        <LoadFailure
          name={name}
          notFound={query.error instanceof ApiFailure && query.error.status === 404}
          message={errorMessage(query.error)}
          onRetry={() => void query.refetch()}
        />
      )}
    </div>
  )
}

/** The same card frame and field rhythm as the form, so the page does not jump
 * when the entry arrives. */
function FormSkeleton() {
  return (
    <Card aria-busy="true">
      <CardHeader className="gap-2">
        <Skeleton className="h-5 w-40" />
        <Skeleton className="h-3 w-2/3" />
      </CardHeader>
      <CardContent className="flex flex-col gap-5">
        {Array.from({ length: 4 }).map((_, i) => (
          <div key={i} className="flex flex-col gap-2">
            <Skeleton className="h-3 w-24" />
            <Skeleton className="h-8 w-full" />
          </div>
        ))}
      </CardContent>
    </Card>
  )
}

function LoadFailure({
  name,
  notFound,
  message,
  onRetry,
}: {
  name: string
  notFound: boolean
  message: string
  onRetry: () => void
}) {
  if (notFound) {
    return (
      <div className="mx-auto mt-16 max-w-md text-center">
        <h1 className="text-xl font-semibold">No project named “{name}”</h1>
        <p className="mt-2 text-sm text-muted-foreground">
          It may have been removed, or the name may be misspelled.
        </p>
        <Link to="/projects" className={buttonVariants({ className: 'mt-6' })}>
          Back to projects
        </Link>
      </div>
    )
  }

  return (
    <div className="flex flex-col gap-4">
      <Alert variant="destructive">
        <AlertTitle>Could not load this project</AlertTitle>
        <AlertDescription>{message}</AlertDescription>
      </Alert>
      <Button type="button" variant="outline" className="w-fit" onClick={onRetry}>
        Retry
      </Button>
    </div>
  )
}

export const projectEditRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: '/projects/$name/edit',
  component: ProjectEdit,
})
