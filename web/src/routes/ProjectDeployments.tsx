import { useMemo, useState } from 'react'
import { Link, createRoute } from '@tanstack/react-router'
import { SettingsIcon } from 'lucide-react'
import { useDeployments } from '../api/queries'
import { errorMessage } from '../api/client'
import {
  DeploymentCardGrid,
  DeploymentCardsSkeleton,
  byNewest,
} from '../components/DeploymentCards'
import { NewDeploymentDialog } from '../components/NewDeploymentDialog'
import { Alert, AlertDescription, AlertTitle } from '../components/ui/alert'
import { Button, buttonVariants } from '../components/ui/button'
import { rootRoute } from './__root'

/*
 * One project's deployments, the screen the sidebar's project entries open. See
 * docs/06-ui.md.
 *
 * The filter is client-side over the polled `/api/deployments` list, the same
 * rows the deployments list renders cut the other way. The title and the branch
 * are the project's, so a deployment that outlives its project (the API
 * deliberately does not consult deployments on delete) still shows up here and
 * can still be opened.
 */
export function ProjectDeployments() {
  const { name } = projectDeploymentsRoute.useParams()
  const query = useDeployments()

  // The create form is a dialog now, not a route; opening it from here
  // preselects this project.
  const [newOpen, setNewOpen] = useState(false)

  const rows = useMemo(
    () => [...(query.data ?? [])].filter((d) => d.project === name).sort(byNewest),
    [query.data, name],
  )

  const hasData = query.data !== undefined
  const isEmpty = hasData && rows.length === 0

  return (
    <div className="space-y-4">
      <div className="flex items-center justify-between gap-4">
        <h1 className="min-w-0 truncate text-xl font-semibold tracking-tight">
          {name}
        </h1>
        {/* A link that looks like a button, as everywhere else: Base UI's
            Button would apply role="button" and take the link role away. The
            gear is the only sign this is configuration rather than a
            deployment action, so it leads. */}
        <Link
          to="/projects/$name/edit"
          params={{ name }}
          className={buttonVariants({ variant: 'secondary' })}
        >
          <SettingsIcon />
          Configure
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
        <DeploymentCardsSkeleton />
      ) : isEmpty ? (
        <EmptyState project={name} onNew={() => setNewOpen(true)} />
      ) : hasData ? (
        <DeploymentCardGrid
          deployments={rows}
          label={`Deployments for ${name}, newest first`}
        />
      ) : null}

      <NewDeploymentDialog
        open={newOpen}
        onOpenChange={setNewOpen}
        project={name}
      />
    </div>
  )
}

/** An empty project screen still has a next step: a deployment from this
 * project. The create form is opened with the project preselected, so the
 * screen's own action does the selection for the user. */
function EmptyState({ project, onNew }: { project: string; onNew: () => void }) {
  return (
    <div className="flex flex-col items-center gap-5 rounded-xl border border-dashed border-border bg-card px-6 py-16 text-center">
      <div className="max-w-md space-y-1">
        <h2 className="text-base font-medium">No deployments yet</h2>
        <p className="text-sm text-muted-foreground">
          Nothing has been deployed from <span className="font-medium">{project}</span>.
          Create one and it will appear here.
        </p>
      </div>
      <Button type="button" onClick={onNew}>
        New deployment
      </Button>
    </div>
  )
}

export const projectDeploymentsRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: '/projects/$name',
  component: ProjectDeployments,
})
