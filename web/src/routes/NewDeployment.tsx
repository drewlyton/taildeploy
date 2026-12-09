import { useEffect, useRef, useState } from 'react'
import type { FormEvent } from 'react'
import { createRoute, useNavigate } from '@tanstack/react-router'
import { useMutation, useQueryClient } from '@tanstack/react-query'
import { ChevronDownIcon, LoaderCircleIcon, PlusIcon, XIcon } from 'lucide-react'
import { rootRoute } from './__root'
import { api, errorMessage } from '../api/client'
import { useProject, useRefs, useProjects } from '../api/queries'
import type { CreateDeployment, Run } from '../api/types'
import { argv, deriveName, nameError, ttlDays } from '../lib/format'
import { cn } from '../lib/utils'
import { RefCombobox } from '../components/RefCombobox'
import { toast } from '../components/ui/toast'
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
import {
  Collapsible,
  CollapsibleContent,
  CollapsibleTrigger,
} from '../components/ui/collapsible'
import { Input } from '../components/ui/input'
import { Label } from '../components/ui/label'
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from '../components/ui/select'

/** One row of the environment editor. `key` and `value` are exactly what the
 * request would carry — never trimmed — so the client validates the bytes the
 * server will see. */
interface EnvRow {
  id: number
  key: string
  value: string
}

/** A legal systemd environment variable name. Mirrors the rule units.ValidateEnv
 * enforces, which is the regexp the API's 422 for run.env is built on. */
const ENV_KEY = /^[A-Za-z_][A-Za-z0-9_]*$/

/** A control character: a byte below 0x20, or DEL. Mirrors units.ValidateEnv,
 * which refuses these because systemd will not carry them in an environment
 * value. JS code units above 0x7f are left alone, which is what the byte-wise
 * Go check does to non-ASCII UTF-8 too. */
const ENV_CONTROL_CHAR = /[\u0000-\u001f\u007f]/

/**
 * Why the API would refuse this row, or undefined when it would not. A row with
 * nothing in it is not an error — it is simply not sent. A row the user has
 * started, though, must carry both halves: a blank name would be a junk entry
 * and a blank value would silently mean something the user did not ask for.
 * The rules mirror units.ValidateEnv: `[A-Za-z_][A-Za-z0-9_]*` names, no
 * repeated names, and no control character in a value.
 */
function envRowError(row: EnvRow, rows: EnvRow[]): string | undefined {
  if (row.key === '' && row.value === '') return undefined
  if (row.key === '') return 'A name is required.'
  if (!ENV_KEY.test(row.key)) {
    return 'A name starts with a letter or underscore and uses only letters, digits, and underscores.'
  }
  if (row.value === '') return 'A value is required.'
  if (ENV_CONTROL_CHAR.test(row.value)) {
    return 'A value cannot contain control characters.'
  }
  if (rows.some((other) => other.id !== row.id && other.key === row.key)) {
    return 'This name is already used by another variable.'
  }
  return undefined
}

/** The request's `run.env`, built from the rows that are fully filled in. Empty
 * rows, and any blank name or value, are left out rather than sent as an empty
 * string, so the project's declared env still applies to everything unnamed. */
function envFromRows(rows: EnvRow[]): Record<string, string> | undefined {
  const env: Record<string, string> = {}
  let any = false
  for (const row of rows) {
    if (row.key === '' || row.value === '') continue
    env[row.key] = row.value
    any = true
  }
  return any ? env : undefined
}

/**
 * The "create a new deployment" form.
 *
 * Only a project is required. Everything else has a server-side fallback, so
 * an empty field is a valid choice rather than an incomplete one: an empty
 * branch means the remote's default, empty commands mean the project's configured
 * argv, an empty name means the deterministic derived name, and no environment
 * rows mean the project's declared env. The form shows the derived name live so
 * the user can see what the URL label will be before committing to it.
 *
 * `build.command` and `run.command` are argv arrays, never shell strings, so the
 * command fields are split on whitespace and the hints say so explicitly.
 *
 * `run.env` is validated here with the same rules the API enforces, so an
 * illegal name or a control character is reported on the row rather than as a
 * 422 after the request.
 */
export function NewDeployment() {
  const navigate = useNavigate()
  const queryClient = useQueryClient()

  const projects = useProjects()
  const projectList = projects.data ?? []

  const [project, setProject] = useState('')
  const refs = useRefs(project)
  const projectEntry = useProject(project)
  const [branch, setBranch] = useState('')
  const [buildCommand, setBuildCommand] = useState('')
  const [startCommand, setStartCommand] = useState('')
  const [name, setName] = useState('')
  const [envRows, setEnvRows] = useState<EnvRow[]>([])
  const [ephemeral, setEphemeral] = useState(true)
  const [temporary, setTemporary] = useState(false)
  const [ttlDaysInput, setTtlDaysInput] = useState('7')

  // A project may declare lifecycle defaults. Prefill the toggles from the
  // entry once per selection: a later refetch must not clobber a toggle the
  // user has since changed. The form then sends the values explicitly, so what
  // is shown is what is created. `appliedProject` is the project whose defaults
  // have been applied, so switching A -> B -> A reapplies A's rather than
  // keeping B's.
  const [appliedProject, setAppliedProject] = useState('')
  useEffect(() => {
    if (project === '' || appliedProject === project) return
    const entry = projectEntry.data
    if (!entry) return
    setEphemeral(entry.ephemeral ?? true)
    setTemporary(entry.temporary ?? false)
    setTtlDaysInput(entry.ttl_days ? String(entry.ttl_days) : '7')
    setAppliedProject(project)
  }, [project, appliedProject, projectEntry.data])

  // Whether the user has opened "Custom options". The section also opens itself
  // whenever a field inside is invalid (see `sectionOpen`).
  const [customOpen, setCustomOpen] = useState(false)

  // Row ids are stable across add/remove so React keeps each input, and the
  // user's focus, with its data; a plain index would shuffle them.
  const nextEnvRowId = useRef(0)
  const envErrors = envRows.map((row) => envRowError(row, envRows))
  const envInvalid = envErrors.some((err) => err !== undefined)

  const addEnvRow = () => {
    const id = nextEnvRowId.current
    nextEnvRowId.current += 1
    setEnvRows((rows) => [...rows, { id, key: '', value: '' }])
  }

  const updateEnvRow = (id: number, patch: Partial<Omit<EnvRow, 'id'>>) => {
    setEnvRows((rows) =>
      rows.map((row) => (row.id === id ? { ...row, ...patch } : row)),
    )
  }

  const removeEnvRow = (id: number) => {
    setEnvRows((rows) => rows.filter((row) => row.id !== id))
  }

  // The preview mirrors internal/naming so what is shown here is what the
  // daemon will store. `default` is informational: its absence never blocks a
  // submission, it only makes the branch slug part of the preview.
  const derived = deriveName(project, branch, refs.data?.default)
  const trimmedName = name.trim()
  // The name the deployment will actually get: what the user typed, or the
  // derived one. The collapsed trigger shows it, so the URL label stays visible
  // while the field that sets it is hidden.
  const effectiveName = trimmedName !== '' ? trimmedName : derived.name
  const nameErr = trimmedName === '' ? undefined : nameError(trimmedName)
  const noProjects = projects.isSuccess && projectList.length === 0

  // The TTL is only read when the toggle is on; a persistent deployment sends
  // no ttl_days. The same positive-integer rule the input hints at is
  // enforced here, so an invalid entry blocks Deploy rather than reaching the
  // API.
  const ttlDaysValue = ttlDays(ttlDaysInput)
  const ttlErr =
    temporary && ttlDaysValue === undefined
      ? 'Enter a whole number of days, 1 or more.'
      : undefined

  // A field inside the reveal blocks Deploy, so the reveal must not be able to
  // hide that field: force the section open while any of them is invalid.
  const customInvalid =
    nameErr !== undefined || envInvalid || ttlErr !== undefined
  const sectionOpen = customOpen || customInvalid

  // Count what differs from the project's own defaults, so a collapsed section
  // still shows that it holds a value the user changed — and a value the
  // project declares is not counted as a user choice.
  const projectEphemeral = projectEntry.data?.ephemeral ?? true
  const projectTemporary = projectEntry.data?.temporary ?? false
  const customCount =
    (trimmedName !== '' ? 1 : 0) +
    (buildCommand.trim() !== '' ? 1 : 0) +
    (startCommand.trim() !== '' ? 1 : 0) +
    envRows.filter((row) => row.key !== '' || row.value !== '').length +
    (ephemeral === projectEphemeral ? 0 : 1) +
    (temporary === projectTemporary ? 0 : 1)

  const create = useMutation({
    mutationFn: (body: CreateDeployment) => api.create(body),
    // The API answers 201 before the build starts, so this arrives immediately.
    // Navigate straight to the detail screen to watch the build, and invalidate
    // the list so the new row is there when the user comes back.
    onSuccess: (deployment) => {
      void queryClient.invalidateQueries({ queryKey: ['deployments'] })
      toast.add({
        title: 'Deploying',
        description: `Building ${deployment.name}.`,
        type: 'success',
      })
      void navigate({ to: '/d/$name', params: { name: deployment.name } })
    },
  })

  const onSubmit = (event: FormEvent<HTMLFormElement>) => {
    event.preventDefault()
    if (
      project === '' ||
      create.isPending ||
      nameErr !== undefined ||
      envInvalid ||
      ttlErr !== undefined
    )
      return

    const body: CreateDeployment = { project, ephemeral, temporary }
    if (branch !== '') body.branch = branch
    if (trimmedName !== '') body.name = trimmedName
    if (temporary && ttlDaysValue !== undefined) {
      body.temporary = true
      body.ttl_days = ttlDaysValue
    }

    const build = argv(buildCommand)
    if (build !== undefined) body.build = { command: build }

    // `run.command` and `run.env` travel together: either may be omitted so the
    // project's configured value still applies, but when both are empty there is
    // no `run` at all.
    const run: Run = {}
    const command = argv(startCommand)
    if (command !== undefined) run.command = command
    const env = envFromRows(envRows)
    if (env !== undefined) run.env = env
    if (run.command !== undefined || run.env !== undefined) body.run = run

    create.mutate(body)
  }

  const submitDisabled =
    project === '' ||
    create.isPending ||
    nameErr !== undefined ||
    envInvalid ||
    ttlErr !== undefined

  return (
    <div className="mx-auto w-full max-w-2xl">
      <form onSubmit={onSubmit} className="flex flex-col">
        <Card>
          <CardHeader>
            <CardTitle>New deployment</CardTitle>
            <CardDescription>
              Build a project at a ref and publish it as a node on the tailnet.
            </CardDescription>
          </CardHeader>

          <CardContent className="flex flex-col gap-5">
            {projects.isError && (
              <Alert variant="destructive">
                <AlertTitle>Could not load projects</AlertTitle>
                <AlertDescription>{errorMessage(projects.error)}</AlertDescription>
              </Alert>
            )}

            <div className="flex flex-col gap-2">
              <Label htmlFor="project">Project</Label>
              <Select
                value={project === '' ? null : project}
                disabled={projects.isPending}
                onValueChange={(value) => {
                  setProject(value ?? '')
                  // The branch belongs to the old project; drop it and let the
                  // combobox remount (key={project}) so its filter clears too.
                  setBranch('')
                }}
              >
                <SelectTrigger
                  id="project"
                  className="w-full"
                  aria-describedby={noProjects ? 'project-hint' : undefined}
                >
                  <SelectValue
                    placeholder={
                      projects.isPending ? 'Loading projects…' : 'Choose a project'
                    }
                  />
                </SelectTrigger>
                <SelectContent>
                  {projectList.map((r) => (
                    <SelectItem key={r} value={r}>
                      {r}
                    </SelectItem>
                  ))}
                </SelectContent>
              </Select>
              {noProjects && (
                <p id="project-hint" className="text-sm text-muted-foreground">
                  No projects are configured. Add one with{' '}
                  <code className="font-mono">taildeploy project add</code> or the API,
                  then reload.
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
                  key={project}
                  id="branch"
                  refs={refs.data?.refs ?? []}
                  defaultBranch={refs.data?.default}
                  value={branch}
                  onChange={setBranch}
                  loading={refs.isPending}
                  disabled={project === ''}
                />
              </div>
              <p id="branch-hint" className="text-sm text-muted-foreground">
                Left empty, the remote's default branch is used, and the
                deployment is named after the project alone.
              </p>
            </div>
          </CardContent>

          {/* Only the project is required, and every field inside this
              section has a server-side fallback. It is forced open while an
              inner field is invalid so a disabled Deploy never hides why. */}
          <Collapsible
            open={sectionOpen}
            onOpenChange={(next) => {
              // While a field inside is invalid the section is pinned open (see
              // `sectionOpen`). Ignore the request rather than recording it: a
              // blocked close that still set `customOpen` would make the
              // section snap shut the instant the field was fixed, taking the
              // field the user is editing with it.
              if (next || !customInvalid) setCustomOpen(next)
            }}
          >
            <CollapsibleTrigger
              render={
                <Button
                  type="button"
                  variant="ghost"
                  className="h-auto w-full justify-between rounded-none border-y px-(--card-spacing) py-3 text-left"
                />
              }
            >
              <span className="flex min-w-0 flex-col gap-0.5">
                <span>Custom options</span>
                <span className="text-xs font-normal text-muted-foreground">
                  {customCount === 0
                    ? "The project's own build, run, and environment are used."
                    : `${customCount} value${customCount === 1 ? '' : 's'} you set.`}
                </span>
              </span>
              <span className="flex min-w-0 items-center gap-2">
                {/* The name is the URL label, so it stays on screen even while
                    the field that sets it is collapsed: the form's promise is
                    that you can see what you will get before committing. */}
                <code
                  className="max-w-40 truncate font-mono text-xs font-normal text-muted-foreground"
                  title={effectiveName}
                >
                  {effectiveName}
                </code>
                {customCount > 0 && (
                  <span
                    aria-hidden="true"
                    className="size-1.5 shrink-0 rounded-full bg-primary"
                  />
                )}
                <ChevronDownIcon
                  className={cn(
                    'shrink-0 transition-transform',
                    sectionOpen && 'rotate-180',
                  )}
                />
              </span>
            </CollapsibleTrigger>

            <CollapsibleContent className="flex flex-col gap-5 px-(--card-spacing) pt-4">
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
                  argument. Quoting and pipes do not work. Left empty, the project's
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
                  argument. Quoting and pipes do not work. Left empty, the project's
                  configured run command is used.
                </p>
              </div>

              <div className="flex flex-col gap-2">
                <Label id="env-label">Environment variables (optional)</Label>
                <div
                  role="group"
                  aria-labelledby="env-label"
                  aria-describedby="env-hint"
                  className="flex flex-col gap-3"
                >
                  {envRows.length > 0 && (
                    <div className="flex flex-col gap-2">
                      <div
                        aria-hidden="true"
                        className="grid grid-cols-[1fr_1fr_auto] items-center gap-2"
                      >
                        <span className="px-3 text-xs font-medium text-muted-foreground">
                          Name
                        </span>
                        <span className="px-3 text-xs font-medium text-muted-foreground">
                          Value
                        </span>
                        <span className="w-9" />
                      </div>
                      {envRows.map((row, i) => {
                        const error = envErrors[i]
                        const errorId = `env-error-${row.id}`
                        return (
                          <div key={row.id} className="flex flex-col gap-1">
                            <div className="grid grid-cols-[1fr_1fr_auto] items-center gap-2">
                              <Input
                                className="font-mono"
                                placeholder="APP_ENV"
                                autoComplete="off"
                                spellCheck={false}
                                value={row.key}
                                onChange={(e) =>
                                  updateEnvRow(row.id, { key: e.target.value })
                                }
                                aria-label={`Environment variable ${i + 1} name`}
                                aria-invalid={error !== undefined}
                                aria-describedby={
                                  error !== undefined ? errorId : undefined
                                }
                              />
                              <Input
                                className="font-mono"
                                placeholder="staging"
                                autoComplete="off"
                                spellCheck={false}
                                value={row.value}
                                onChange={(e) =>
                                  updateEnvRow(row.id, { value: e.target.value })
                                }
                                aria-label={`Environment variable ${i + 1} value`}
                                aria-invalid={error !== undefined}
                                aria-describedby={
                                  error !== undefined ? errorId : undefined
                                }
                              />
                              <Button
                                type="button"
                                variant="ghost"
                                size="icon"
                                aria-label={`Remove environment variable ${i + 1}`}
                                onClick={() => removeEnvRow(row.id)}
                              >
                                <XIcon />
                              </Button>
                            </div>
                            {error !== undefined && (
                              <p
                                id={errorId}
                                role="alert"
                                className="text-sm text-destructive"
                              >
                                {error}
                              </p>
                            )}
                          </div>
                        )
                      })}
                    </div>
                  )}
                  <div>
                    <Button type="button" variant="outline" size="sm" onClick={addEnvRow}>
                      <PlusIcon />
                      Add variable
                    </Button>
                  </div>
                </div>
                <p id="env-hint" className="text-sm text-muted-foreground">
                  Left empty, the project's configured environment is used. These
                  values are not secret: they are stored with the deployment and
                  read back by the API.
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

              <div className="flex flex-col gap-2">
                <div className="flex items-center gap-2">
                  <Checkbox
                    id="temporary"
                    checked={temporary}
                    onCheckedChange={(checked) => setTemporary(checked === true)}
                    aria-describedby="temporary-hint"
                  />
                  <Label htmlFor="temporary">Temporary</Label>
                </div>
                <p id="temporary-hint" className="text-sm text-muted-foreground">
                  A temporary deployment expires on a deadline and is stopped
                  automatically. This is different from an ephemeral node, which is
                  reaped only once it goes offline.
                </p>
                {temporary && (
                  <div className="mt-1 flex flex-col gap-1">
                    <Label htmlFor="ttl-days">Expires after (days)</Label>
                    <Input
                      id="ttl-days"
                      type="number"
                      min={1}
                      step={1}
                      inputMode="numeric"
                      className="w-32"
                      value={ttlDaysInput}
                      onChange={(e) => setTtlDaysInput(e.target.value)}
                      aria-invalid={ttlErr !== undefined}
                      aria-describedby={
                        ttlErr !== undefined ? 'ttl-hint ttl-error' : 'ttl-hint'
                      }
                    />
                    <p id="ttl-hint" className="text-sm text-muted-foreground">
                      A whole number of days. The deployment is stopped
                      automatically when this much time has passed; the deadline
                      is fixed when it is created.
                    </p>
                    {ttlErr !== undefined && (
                      <p id="ttl-error" role="alert" className="text-sm text-destructive">
                        {ttlErr}
                      </p>
                    )}
                  </div>
                )}
              </div>
            </CollapsibleContent>
          </Collapsible>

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
              The build runs in the background, so you are taken to the
              deployment straight away to watch it.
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
