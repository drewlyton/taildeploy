import { useState } from 'react'
import type { ReactNode } from 'react'
import { Link, createRoute, useNavigate } from '@tanstack/react-router'
import { useMutation, useQueryClient } from '@tanstack/react-query'
import { TriangleAlertIcon } from 'lucide-react'
import { ApiFailure, api, errorMessage } from '../api/client'
import { useDeployment } from '../api/queries'
import { BUSY_STATES } from '../api/types'
import type { Deployment } from '../api/types'
import { StateBadge } from '../components/StateBadge'
import { UrlField } from '../components/UrlField'
import { LogPane } from '../components/LogPane'
import { ConfirmDialog } from '../components/ConfirmDialog'
import { toast } from '../components/ui/toast'
import { Button, buttonVariants } from '../components/ui/button'
import {
  Card,
  CardContent,
  CardFooter,
  CardHeader,
  CardTitle,
} from '../components/ui/card'
import { Alert, AlertDescription, AlertTitle } from '../components/ui/alert'
import { Badge } from '../components/ui/badge'
import { expiresIn, shortCommit, when } from '../lib/format'
import { rootRoute } from './__root'

/**
 * The deployment detail screen.
 *
 * The URL is the object of value, so it is the first thing on the page: copy
 * and open are one gesture, above the fold. Everything else — metadata,
 * actions, the two log tails — sits below it. There is deliberately no
 * timeline: the API exposes three timestamps and no transition history, so a
 * timeline would be fabricated.
 */
export function DeploymentDetail() {
  const { name } = deploymentRoute.useParams()
  const navigate = useNavigate()
  const queryClient = useQueryClient()

  const [confirmStop, setConfirmStop] = useState(false)
  const [confirmResume, setConfirmResume] = useState(false)
  const [confirmDelete, setConfirmDelete] = useState(false)

  const query = useDeployment(name)

  // Events and mutations both converge on a refetch. The event stream is a
  // notification, not the truth, so invalidating is enough here too.
  const invalidate = () => {
    void queryClient.invalidateQueries({ queryKey: ['deployments'] })
    void queryClient.invalidateQueries({ queryKey: ['deployment', name] })
  }

  const redeploy = useMutation({
    mutationFn: () => api.redeploy(name),
    onSuccess: () => {
      invalidate()
      toast.add({
        title: 'Redeploying',
        description: `Rebuilding ${name} from its current ref.`,
        type: 'success',
      })
    },
  })
  const resume = useMutation({
    mutationFn: () => api.resume(name),
    onSuccess: () => {
      invalidate()
      toast.add({
        title: 'Resuming',
        description: `Bringing ${name} back at the same URL.`,
        type: 'success',
      })
    },
  })
  const restart = useMutation({
    mutationFn: () => api.restart(name),
    onSuccess: () => {
      invalidate()
      toast.add({
        title: 'Restarting',
        description: `Restarting the application for ${name}.`,
        type: 'success',
      })
    },
  })
  const stop = useMutation({
    mutationFn: () => api.stop(name),
    onSuccess: () => {
      invalidate()
      toast.add({
        title: 'Stopped',
        description: `${name} is down. It can be resumed at the same URL.`,
        type: 'success',
      })
    },
  })
  const remove = useMutation({
    mutationFn: () => api.remove(name),
    onSuccess: () => {
      invalidate()
      toast.add({
        title: 'Deleted',
        description: `${name} and its node are gone.`,
        type: 'success',
      })
    },
  })

  if (query.isPending) return <LoadingDetail />

  if (query.isError) {
    const notFound = query.error instanceof ApiFailure && query.error.status === 404
    return (
      <LoadFailure
        name={name}
        notFound={notFound}
        message={errorMessage(query.error)}
        onRetry={() => void query.refetch()}
      />
    )
  }

  const d = query.data
  if (d === undefined) return <LoadingDetail />

  const pending =
    redeploy.isPending ||
    resume.isPending ||
    restart.isPending ||
    stop.isPending ||
    remove.isPending
  const busy = BUSY_STATES.has(d.state)
  const actionError =
    redeploy.error ?? resume.error ?? restart.error ?? stop.error ?? remove.error
  const failed = d.state === 'failed' && d.error !== ''

  return (
    <div className="flex flex-col gap-6">
      <header className="flex flex-col gap-3">
        <Link
          to="/deployments"
          className="w-fit text-sm text-muted-foreground transition-colors hover:text-foreground"
        >
          ← Deployments
        </Link>
        <div className="flex flex-wrap items-center gap-3">
          <h1 className="text-2xl font-semibold tracking-tight">{d.name}</h1>
          <StateBadge state={d.state} />
        </div>
      </header>

      {/* The value of the screen, before anything else. */}
      <Card>
        <CardHeader>
          <CardTitle>URL</CardTitle>
        </CardHeader>
        <CardContent>
          <UrlField url={d.url} state={d.state} />
        </CardContent>
      </Card>

      {/* A failure answers its three questions here: the reported reason, a
          pointer to the log that holds the tail, and both panes below. The
          cause is never invented when the API did not report one. */}
      {failed && (
        <Alert variant="destructive">
          <TriangleAlertIcon />
          <AlertTitle>This deployment failed</AlertTitle>
          <AlertDescription>
            <p className="font-mono text-xs break-words whitespace-pre-wrap">{d.error}</p>
            <p className="mt-2">{failureHint(d.error)}</p>
          </AlertDescription>
        </Alert>
      )}

      {actionError !== null && (
        <Alert variant="destructive">
          <TriangleAlertIcon />
          <AlertTitle>Action failed</AlertTitle>
          <AlertDescription>{errorMessage(actionError)}</AlertDescription>
        </Alert>
      )}

      <Card>
        <CardHeader>
          <CardTitle>Details</CardTitle>
        </CardHeader>
        <CardContent>
          <MetaGrid deployment={d} />
        </CardContent>
      </Card>

      <Card>
        <CardHeader>
          <CardTitle>Actions</CardTitle>
        </CardHeader>
        <CardFooter className="flex-wrap">
          {d.state === 'stopped' ? (
            // A stopped deployment cannot be redeployed; the API resumes it.
            // Resume rebuilds from the current ref and returns it to `building`,
            // the same path redeploy takes.
            <Button
              type="button"
              onClick={() => setConfirmResume(true)}
              disabled={pending}
            >
              Resume
            </Button>
          ) : (
            <Button
              type="button"
              onClick={() => redeploy.mutate()}
              disabled={pending || busy}
            >
              Redeploy
            </Button>
          )}
          <Button
            type="button"
            variant="outline"
            onClick={() => restart.mutate()}
            disabled={pending || busy || d.state === 'stopped'}
            title={
              d.state === 'stopped'
                ? 'A stopped deployment cannot be restarted. Resume it instead.'
                : undefined
            }
          >
            Restart
          </Button>
          {/* Stop is visually distinct from Redeploy: it takes the node down,
              so it carries a destructive accent and confirms first. */}
          <Button
            type="button"
            variant="outline"
            className="border-destructive/40 text-destructive hover:bg-destructive/10 hover:text-destructive"
            onClick={() => setConfirmStop(true)}
            disabled={pending}
          >
            Stop
          </Button>
          <Button
            type="button"
            variant="destructive"
            onClick={() => setConfirmDelete(true)}
            disabled={pending}
          >
            Delete
          </Button>
        </CardFooter>
      </Card>

      <Card>
        <CardHeader>
          <CardTitle>Logs</CardTitle>
        </CardHeader>
        <CardContent>
          <div className="grid gap-4 lg:grid-cols-2">
            <LogPane name={d.name} stream="build" title="Build" />
            <LogPane name={d.name} stream="app" title="Application" />
          </div>
        </CardContent>
      </Card>

      <ConfirmDialog
        open={confirmResume}
        onOpenChange={setConfirmResume}
        title="Resume deployment"
        description={
          <>
            Resume <strong>{d.name}</strong>? It is rebuilt from its current ref and
            brought back up.
          </>
        }
        confirmLabel="Resume"
        confirmVariant="default"
        onConfirm={() =>
          resume.mutate(undefined, { onSettled: () => setConfirmResume(false) })
        }
        pending={resume.isPending}
      />

      <ConfirmDialog
        open={confirmStop}
        onOpenChange={setConfirmStop}
        title="Stop deployment"
        description={
          <>
            Stop <strong>{d.name}</strong>? The application and its node are taken
            down. The deployment stays and can be resumed at the same URL.
          </>
        }
        confirmLabel="Stop"
        onConfirm={() =>
          stop.mutate(undefined, { onSettled: () => setConfirmStop(false) })
        }
        pending={stop.isPending}
      />

      <ConfirmDialog
        open={confirmDelete}
        onOpenChange={setConfirmDelete}
        title="Delete deployment"
        description={
          <>
            Delete <strong>{d.name}</strong>? This stops the application, removes
            its node, and deletes its state. It cannot be undone.
          </>
        }
        confirmLabel="Delete"
        onConfirm={() =>
          remove.mutate(undefined, {
            onSuccess: () => navigate({ to: '/deployments' }),
            onSettled: () => setConfirmDelete(false),
          })
        }
        pending={remove.isPending}
      />
    </div>
  )
}

function MetaGrid({ deployment }: { deployment: Deployment }) {
  const d = deployment
  return (
    <dl className="grid grid-cols-1 gap-x-8 gap-y-4 sm:grid-cols-2 lg:grid-cols-3">
      <MetaRow label="Project">
        {d.project !== '' ? (
          <Link
            to="/projects/$name"
            params={{ name: d.project }}
            className="font-medium break-words underline-offset-3 hover:underline"
          >
            {d.project}
          </Link>
        ) : (
          <span className="text-muted-foreground">—</span>
        )}
      </MetaRow>
      <MetaRow label="Ref">
        {d.ref !== '' ? (
          <span className="font-mono break-words">{d.ref}</span>
        ) : (
          <span className="text-muted-foreground">Pinned commit (no branch tracked)</span>
        )}
      </MetaRow>
      <MetaRow label="Commit">
        <span className="font-mono" title={d.commit === '' ? undefined : d.commit}>
          {shortCommit(d.commit)}
        </span>
      </MetaRow>
      <MetaRow label="Ports">
        {d.ports.length > 0 ? (
          <span className="font-mono tabular">{d.ports.join(', ')}</span>
        ) : (
          <span className="text-muted-foreground">—</span>
        )}
      </MetaRow>
      <MetaRow label="Tag">
        {d.tag !== '' ? (
          <Badge variant="outline" className="font-mono">
            {d.tag}
          </Badge>
        ) : (
          <span className="text-muted-foreground">—</span>
        )}
      </MetaRow>
      <MetaRow label="Tracked">
        <Badge variant={d.tracked ? 'default' : 'outline'}>
          {d.tracked ? 'tracked' : 'untracked'}
        </Badge>
      </MetaRow>
      <MetaRow label="Ephemeral">
        <Badge variant={d.ephemeral ? 'default' : 'outline'}>
          {d.ephemeral ? 'ephemeral' : 'persistent'}
        </Badge>
      </MetaRow>
      {d.temporary && (
        <MetaRow label="Expires">
          <span title={d.expires_at === '' ? undefined : when(d.expires_at)}>
            {expiresIn(d.expires_at)}
          </span>
        </MetaRow>
      )}
      <MetaRow label="Created">{when(d.created_at)}</MetaRow>
      <MetaRow label="Built">{when(d.built_at)}</MetaRow>
      <MetaRow label="Updated">{when(d.updated_at)}</MetaRow>
    </dl>
  )
}

function MetaRow({ label, children }: { label: string; children: ReactNode }) {
  return (
    <div className="flex min-w-0 flex-col gap-1">
      <dt className="text-xs font-medium tracking-wide text-muted-foreground uppercase">
        {label}
      </dt>
      <dd className="text-sm">{children}</dd>
    </div>
  )
}

function LoadingDetail() {
  return (
    <div className="flex flex-col gap-6" aria-busy="true">
      <span role="status" className="sr-only">
        Loading deployment…
      </span>
      <div className="h-8 w-56 animate-pulse rounded-md bg-muted" />
      <div className="h-20 w-full animate-pulse rounded-xl bg-muted" />
      <div className="h-44 w-full animate-pulse rounded-xl bg-muted" />
      <div className="grid gap-4 lg:grid-cols-2">
        <div className="h-80 animate-pulse rounded-lg bg-muted" />
        <div className="h-80 animate-pulse rounded-lg bg-muted" />
      </div>
    </div>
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
        <h1 className="text-xl font-semibold">No deployment named “{name}”</h1>
        <p className="mt-2 text-sm text-muted-foreground">
          It may have been removed, or the name may be misspelled.
        </p>
        <Link to="/deployments" className={buttonVariants({ className: 'mt-6' })}>
          Back to deployments
        </Link>
      </div>
    )
  }

  return (
    <div className="mx-auto mt-16 flex max-w-md flex-col gap-4">
      <Alert variant="destructive">
        <TriangleAlertIcon />
        <AlertTitle>Could not load this deployment</AlertTitle>
        <AlertDescription>{message}</AlertDescription>
      </Alert>
      <Button type="button" variant="outline" className="w-fit" onClick={onRetry}>
        Retry
      </Button>
    </div>
  )
}

/**
 * Suggests which log tail to read, heuristically, from the reason the API
 * reported. It is a pointer, not a diagnosis: an unrecognised message still
 * sends the reader to both tails, and the raw `error` is always shown above it.
 */
function failureHint(error: string): string {
  const e = error.toLowerCase()
  if (/(build|npm|yarn|pnpm|compile|install|dependenc)/.test(e)) {
    return 'The build appears to have failed. The Build log below holds the tail; the application never started.'
  }
  if (/(auth|tailscale|node|register|join)/.test(e)) {
    return 'The node does not appear to have joined the tailnet. A rejected or expired auth key is the usual cause; the Application log is empty if the app never started.'
  }
  if (/(ready|readiness|health|listen|port|start|timeout)/.test(e)) {
    return 'The build appears to have succeeded but the application never became ready. The Application log below holds the tail.'
  }
  return 'Read the Build and Application logs below for the tail.'
}

export const deploymentRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: '/d/$name',
  component: DeploymentDetail,
})
