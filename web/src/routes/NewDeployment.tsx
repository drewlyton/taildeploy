import { useState } from 'react'
import type { FormEvent } from 'react'
import { createRoute, useNavigate } from '@tanstack/react-router'
import { useMutation, useQueryClient } from '@tanstack/react-query'
import { LoaderCircleIcon } from 'lucide-react'
import { rootRoute } from './__root'
import { api, errorMessage } from '../api/client'
import { useRefs, useRepos } from '../api/queries'
import type { CreateDeployment } from '../api/types'
import { argv, deriveName, nameError } from '../lib/format'
import { RefCombobox } from '../components/RefCombobox'
import { Alert, AlertDescription, AlertTitle } from '../components/ui/alert'
import { Button } from '../components/ui/button'
import {
  Card,
  CardContent,
  CardDescription,
  CardFooter,
  CardHeader,
  CardTitle,
} from '../components/ui/card'
import { Checkbox } from '../components/ui/checkbox'
import { Input } from '../components/ui/input'
import { Label } from '../components/ui/label'
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from '../components/ui/select'

/**
 * The "create a new deployment" form.
 *
 * Only a repository is required. Everything else has a server-side fallback, so
 * an empty field is a valid choice rather than an incomplete one: an empty
 * branch means the remote's default, empty commands mean the repo's configured
 * argv, and an empty name means the deterministic derived name. The form shows
 * the derived name live so the user can see what the URL label will be before
 * committing to it.
 *
 * `build.command` and `run.command` are argv arrays, never shell strings, so the
 * command fields are split on whitespace and the hints say so explicitly.
 */
export function NewDeployment() {
  const navigate = useNavigate()
  const queryClient = useQueryClient()

  const repos = useRepos()
  const repoList = repos.data ?? []

  const [repo, setRepo] = useState('')
  const refs = useRefs(repo)
  const [branch, setBranch] = useState('')
  const [buildCommand, setBuildCommand] = useState('')
  const [startCommand, setStartCommand] = useState('')
  const [name, setName] = useState('')
  const [ephemeral, setEphemeral] = useState(true)

  // The preview mirrors internal/naming so what is shown here is what the
  // daemon will store. `default` is informational: its absence never blocks a
  // submission, it only makes the branch slug part of the preview.
  const derived = deriveName(repo, branch, refs.data?.default)
  const trimmedName = name.trim()
  const nameErr = trimmedName === '' ? undefined : nameError(trimmedName)
  const noRepos = repos.isSuccess && repoList.length === 0

  const create = useMutation({
    mutationFn: (body: CreateDeployment) => api.create(body),
    // The API answers 201 before the build starts, so this arrives immediately.
    // Navigate straight to the detail screen to watch the build, and invalidate
    // the list so the new row is there when the user comes back.
    onSuccess: (deployment) => {
      void queryClient.invalidateQueries({ queryKey: ['deployments'] })
      void navigate({ to: '/d/$name', params: { name: deployment.name } })
    },
  })

  const onSubmit = (event: FormEvent<HTMLFormElement>) => {
    event.preventDefault()
    if (repo === '' || create.isPending || nameErr !== undefined) return

    const body: CreateDeployment = { repo, ephemeral }
    if (branch !== '') body.branch = branch
    if (trimmedName !== '') body.name = trimmedName

    const build = argv(buildCommand)
    if (build !== undefined) body.build = { command: build }

    const run = argv(startCommand)
    if (run !== undefined) body.run = { command: run }

    create.mutate(body)
  }

  const submitDisabled = repo === '' || create.isPending || nameErr !== undefined

  return (
    <div className="mx-auto w-full max-w-2xl">
      <form onSubmit={onSubmit} className="flex flex-col">
        <Card>
          <CardHeader>
            <CardTitle>New deployment</CardTitle>
            <CardDescription>
              Build a repository at a ref and publish it as a node on the tailnet.
            </CardDescription>
          </CardHeader>

          <CardContent className="flex flex-col gap-5">
            {repos.isError && (
              <Alert variant="destructive">
                <AlertTitle>Could not load repositories</AlertTitle>
                <AlertDescription>{errorMessage(repos.error)}</AlertDescription>
              </Alert>
            )}

            <div className="flex flex-col gap-2">
              <Label htmlFor="repo">Repository</Label>
              <Select
                value={repo}
                disabled={repos.isPending}
                onValueChange={(value) => {
                  setRepo(value)
                  // The branch belongs to the old repo; drop it and let the
                  // combobox remount (key={repo}) so its filter clears too.
                  setBranch('')
                }}
              >
                <SelectTrigger
                  id="repo"
                  aria-describedby={noRepos ? 'repo-hint' : undefined}
                >
                  <SelectValue
                    placeholder={
                      repos.isPending ? 'Loading repositories…' : 'Choose a repository'
                    }
                  />
                </SelectTrigger>
                <SelectContent>
                  {repoList.map((r) => (
                    <SelectItem key={r} value={r}>
                      {r}
                    </SelectItem>
                  ))}
                </SelectContent>
              </Select>
              {noRepos && (
                <p id="repo-hint" className="text-sm text-muted-foreground">
                  No repositories are configured. Add a{' '}
                  <code className="font-mono">[[repo]]</code> block to the daemon's
                  config, then reload.
                </p>
              )}
            </div>

            <div className="flex flex-col gap-2">
              <Label htmlFor="branch" id="branch-label">
                Branch (optional)
              </Label>
              {/* RefCombobox owns the attributes on its own input, so the hint is
                  attached to the group that contains it. */}
              <div
                role="group"
                aria-labelledby="branch-label"
                aria-describedby="branch-hint"
              >
                <RefCombobox
                  key={repo}
                  id="branch"
                  refs={refs.data?.refs ?? []}
                  defaultBranch={refs.data?.default}
                  value={branch}
                  onChange={setBranch}
                  loading={refs.isPending}
                  disabled={repo === ''}
                />
              </div>
              <p id="branch-hint" className="text-sm text-muted-foreground">
                Left empty, the remote's default branch is used, and the deployment is
                named after the repository alone.
              </p>
            </div>

            <div className="flex flex-col gap-2">
              <Label htmlFor="build">Build command (optional)</Label>
              <Input
                id="build"
                className="font-mono"
                placeholder="npm ci"
                autoComplete="off"
                spellCheck={false}
                value={buildCommand}
                onChange={(e) => setBuildCommand(e.target.value)}
                aria-describedby="build-hint"
              />
              <p id="build-hint" className="text-sm text-muted-foreground">
                An argv, not a shell string: space-separated with one token per
                argument. Quoting and pipes do not work. Left empty, the repo's
                configured build is used.
              </p>
            </div>

            <div className="flex flex-col gap-2">
              <Label htmlFor="start">Start command (optional)</Label>
              <Input
                id="start"
                className="font-mono"
                placeholder="npm start"
                autoComplete="off"
                spellCheck={false}
                value={startCommand}
                onChange={(e) => setStartCommand(e.target.value)}
                aria-describedby="start-hint"
              />
              <p id="start-hint" className="text-sm text-muted-foreground">
                An argv, not a shell string: space-separated with one token per
                argument. Quoting and pipes do not work. Left empty, the repo's
                configured run command is used.
              </p>
            </div>

            <div className="flex flex-col gap-2">
              <Label htmlFor="name">Name (optional)</Label>
              <Input
                id="name"
                placeholder={derived.name}
                autoComplete="off"
                spellCheck={false}
                value={name}
                onChange={(e) => setName(e.target.value)}
                aria-invalid={nameErr !== undefined}
                aria-describedby={
                  nameErr !== undefined ? 'name-hint name-error' : 'name-hint'
                }
              />
              <p id="name-hint" className="text-sm text-muted-foreground">
                {trimmedName === '' ? (
                  <>
                    Derived name:{' '}
                    <code className="font-mono text-foreground">{derived.name}</code>
                    {derived.truncated
                      ? ' — the server appends a short hash, because it exceeds the label limit.'
                      : '.'}
                  </>
                ) : (
                  <>
                    Overrides the derived name{' '}
                    <code className="font-mono text-foreground">{derived.name}</code>. The
                    name becomes the URL label.
                  </>
                )}
              </p>
              {nameErr !== undefined && (
                <p id="name-error" role="alert" className="text-sm text-destructive">
                  {nameErr}
                </p>
              )}
            </div>

            <div className="flex flex-col gap-2">
              <div className="flex items-center gap-2">
                <Checkbox
                  id="ephemeral"
                  checked={ephemeral}
                  onCheckedChange={(checked) => setEphemeral(checked === true)}
                  aria-describedby="ephemeral-hint"
                />
                <Label htmlFor="ephemeral">Ephemeral node</Label>
              </div>
              <p id="ephemeral-hint" className="text-sm text-muted-foreground">
                Control reaps an ephemeral node when it goes offline. A preview should be
                ephemeral; a long-running service should not.
              </p>
            </div>
          </CardContent>

          <CardFooter className="flex-col items-stretch gap-3">
            {create.isError && (
              <Alert variant="destructive">
                <AlertTitle>Could not create the deployment</AlertTitle>
                <AlertDescription>{errorMessage(create.error)}</AlertDescription>
              </Alert>
            )}
            <Button type="submit" disabled={submitDisabled}>
              {create.isPending && <LoaderCircleIcon className="animate-spin" />}
              Deploy
            </Button>
            <p className="text-sm text-muted-foreground">
              The build runs in the background, so you are taken to the deployment
              straight away to watch it.
            </p>
          </CardFooter>
        </Card>
      </form>
    </div>
  )
}

export const newRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: '/new',
  component: NewDeployment,
})
