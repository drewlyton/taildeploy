import { useRef, useState } from 'react'
import type { FormEvent, ReactNode } from 'react'
import { Link, useNavigate } from '@tanstack/react-router'
import { useMutation, useQueryClient } from '@tanstack/react-query'
import { LoaderCircleIcon } from 'lucide-react'
import { api, errorMessage } from '../api/client'
import type { Build, Project, ProjectWrite, Run } from '../api/types'
import { argv, argvLine, runCommandError } from '../lib/format'
import { envFromRows, envRowError } from '../lib/env'
import type { EnvRow } from '../lib/env'
import { ConfirmDialog } from './ConfirmDialog'
import { EnvRows } from './EnvRows'
import { toast } from './ui/toast'
import { Alert, AlertDescription, AlertTitle } from './ui/alert'
import { Button, buttonVariants } from './ui/button'
import {
  Card,
  CardContent,
  CardDescription,
  CardFooter,
  CardHeader,
  CardTitle,
} from './ui/card'
import { Input } from './ui/input'
import { Textarea } from './ui/textarea'
import { BuildCommandHelp, RunCommandHelp } from './CommandHelp'
import { Label } from './ui/label'
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from './ui/select'

/** The three states a lifecycle field can be in. "inherit" omits the field from
 * the write, which the API reads as "the constant"; the other two send an
 * explicit boolean. A plain checkbox could not express the difference, and
 * `PUT` treats an omitted field as clearing the override. */
type Tri = 'inherit' | 'on' | 'off'

/** Base UI's Select hands back `unknown`-ish values; anything that is not an
 * explicit on/off is the inherit choice. */
function toTri(value: unknown): Tri {
  return value === 'on' || value === 'off' ? value : 'inherit'
}

/** A stored lifecycle pointer as the tri-state the control shows. An omitted
 * field is "inherit the constant"; an explicit `false` is "always off". */
function fromTri(value: boolean | undefined): Tri {
  return value === undefined ? 'inherit' : value ? 'on' : 'off'
}

/**
 * A command field: the text the user edits, and the argv it means.
 *
 * The text is not a round trip for a command whose argument itself carries
 * whitespace — `["/bin/sh","-c","cd web && npm ci"]` is the documented escape
 * hatch for a package in a monorepo, and re-splitting it would silently turn it
 * into four arguments. So the argv the entry was loaded with is kept verbatim
 * and used for as long as the field is untouched; the text's argv rule applies
 * only once the user edits it, which is what the field's hint says.
 *
 * `spaced` is the part the preserve rule cannot save the user from: the loaded
 * command has an argument that itself contains whitespace, so the moment the
 * line is edited that argument is gone. The field says so rather than letting
 * it disappear on the first keystroke.
 */
function useArgv(initial: string[] | undefined) {
  const loaded = argvLine(initial)
  const [text, setText] = useState(loaded)
  const spaced = initial !== undefined && initial.some((arg) => /\s/.test(arg))
  return {
    text,
    onChange: setText,
    value: text === loaded ? initial : argv(text),
    spaced,
    untouched: text === loaded,
  }
}

function rowsFromEnv(env: Record<string, string> | undefined): EnvRow[] {
  return Object.entries(env ?? {}).map(([key, value], id) => ({ id, key, value }))
}

/**
 * Why the API would refuse this project name, or undefined when it would not.
 * Mirrors projects.Validate: a name is the identity and a single path segment,
 * so it is required and may be neither "." nor ".." nor carry a separator.
 *
 * Deliberately not `nameError` from lib/format.ts: that enforces the
 * deployment naming rules — a clean slug, and the reserved name "ui" — which
 * are stricter than a project name and would refuse names the API accepts.
 */
function projectNameError(name: string): string | undefined {
  if (name === '') return 'A name is required.'
  if (name === '.' || name === '..' || /[/\\]/.test(name)) {
    return 'A name is a single path segment: no "/" and no "\\".'
  }
  return undefined
}

/**
 * Why the API would refuse this `ttl_days`, or undefined when it would not. The
 * field is a whole number of days, zero or more: zero is the constant (7 when
 * temporary), so it is not an error. Only a negative value or a non-integer is
 * refused here rather than sent for the server to answer with a 422.
 */
function ttlDaysError(value: string): string | undefined {
  const s = value.trim()
  if (s === '') return undefined
  if (s.startsWith('-')) return 'A lifetime cannot be negative.'
  if (!/^[0-9]+$/.test(s)) return 'Enter a whole number of days, zero or more.'
  return undefined
}

/** Why the API would refuse this `run.ports`, or undefined when it would not.
 * Empty omits the override; zero means "inherit the default", not an error. */
function portsError(value: string): string | undefined {
  const s = value.trim()
  if (s === '') return undefined
  if (s.startsWith('-')) return 'Ports cannot be negative.'
  if (!/^[0-9]+$/.test(s)) return 'Enter a whole number of ports, zero or more.'
  return undefined
}

type Props = { mode: 'create' } | { mode: 'edit'; initial: Project }

/**
 * The project add/edit form, shared by `/projects/new` and
 * `/projects/$name/edit`.
 *
 * A project write is a whole-entry replacement, so a field the payload omits is
 * *cleared*. The form therefore sends `build`/`run` only when at least one
 * field inside is set, and sends a lifecycle field only when it is not
 * "inherit" — an omitted lifecycle field means the constant, which is different
 * from an explicit `false`.
 *
 * On edit the entry has already loaded before this renders (the route gates
 * it), so the initial values can never be an empty placeholder that would wipe
 * the overrides on save. The name is read-only there: `PUT` cannot rename, and
 * the name is the entry's identity.
 */
export function ProjectForm(props: Props) {
  const navigate = useNavigate()
  const queryClient = useQueryClient()
  const initial: Project | undefined = props.mode === 'edit' ? props.initial : undefined

  const [name, setName] = useState(initial?.name ?? '')
  const [url, setUrl] = useState(initial?.url ?? '')
  // Each command field carries both what the line says and the argv it means;
  // see useArgv for why the loaded argv is not re-derived from the line.
  const buildBefore = useArgv(initial?.build?.before)
  const buildCommand = useArgv(initial?.build?.command)
  const startCommand = useArgv(initial?.run?.command)
  const [portsInput, setPortsInput] = useState(
    initial?.run?.ports ? String(initial.run.ports) : '',
  )
  const [health, setHealth] = useState(initial?.run?.health ?? '')
  const [envRows, setEnvRows] = useState<EnvRow[]>(() => rowsFromEnv(initial?.run?.env))
  const [ephemeral, setEphemeral] = useState<Tri>(fromTri(initial?.ephemeral))
  const [temporary, setTemporary] = useState<Tri>(fromTri(initial?.temporary))
  const [ttlDaysInput, setTtlDaysInput] = useState(
    initial?.ttl_days ? String(initial.ttl_days) : '',
  )

  // Which fields the user has edited. A field's error is shown only once it has
  // been touched: the create form starts blank, and "A name is required." on
  // first paint is noise for a form nobody has used yet. An empty name or URL
  // still keeps Save disabled (see `invalid` below), so nothing is silently
  // submitted without them.
  const [touched, setTouched] = useState<
    Record<'name' | 'url' | 'start' | 'ports' | 'ttl', boolean>
  >({ name: false, url: false, start: false, ports: false, ttl: false })
  const touch = (field: keyof typeof touched) =>
    setTouched((t) => (t[field] ? t : { ...t, [field]: true }))

  // Row ids are stable across add/remove so React keeps each input, and the
  // user's focus, with its data; a plain index would shuffle them.
  const nextEnvRowId = useRef(envRows.length)
  const envInvalid = envRows.some(
    (row) => envRowError(row, envRows, { allowEmptyValue: true }) !== undefined,
  )

  const addEnvRow = () => {
    const id = nextEnvRowId.current
    nextEnvRowId.current += 1
    setEnvRows((rows) => [...rows, { id, key: '', value: '' }])
  }

  const updateEnvRow = (id: number, patch: Partial<Omit<EnvRow, 'id'>>) => {
    setEnvRows((rows) => rows.map((row) => (row.id === id ? { ...row, ...patch } : row)))
  }

  const removeEnvRow = (id: number) => {
    setEnvRows((rows) => rows.filter((row) => row.id !== id))
  }

  // Client-side rules mirror the server exactly and no further: only a create's
  // name is validated (an edit cannot change it), only `run.command` carries
  // the systemd relative-path rule, and the whole write is refused by an
  // invalid field so the reason is inline rather than a 422 after the request.
  const trimmedName = name.trim()
  const nameErr = props.mode === 'create' ? projectNameError(trimmedName) : undefined
  const urlErr = url.trim() === '' ? 'A source URL is required.' : undefined
  // A project must declare its run script: there is no host default to fall
  // back to, so an empty start command is an error rather than "leave it to the
  // host".
  const startErr =
    startCommand.value === undefined
      ? 'A start command is required.'
      : runCommandError(startCommand.value)
  const portsErr = portsError(portsInput)
  // The lifetime is read only when the project says it is temporary; the
  // constant for temporary is off, so "inherit" never shows the field. An
  // "always on" project may leave it empty, which means the constant 7.
  const ttlErr = temporary === 'on' ? ttlDaysError(ttlDaysInput) : undefined

  // The errors as shown, which withhold an untouched field's message. `invalid`
  // below still uses the raw errors, so Save is disabled until the form is
  // complete whatever is on screen.
  const shownNameErr = touched.name ? nameErr : undefined
  const shownUrlErr = touched.url ? urlErr : undefined
  const shownStartErr = touched.start ? startErr : undefined
  const shownPortsErr = touched.ports ? portsErr : undefined
  const shownTtlErr = touched.ttl ? ttlErr : undefined

  const invalid =
    nameErr !== undefined ||
    urlErr !== undefined ||
    startErr !== undefined ||
    portsErr !== undefined ||
    ttlErr !== undefined ||
    envInvalid

  const save = useMutation({
    mutationFn: (body: ProjectWrite) =>
      props.mode === 'edit'
        ? api.updateProject(props.initial.name, body)
        : api.createProject(body),
    // Invalidate the name list and the entry: the list screen fans out from the
    // names, and the create form's project picker reads the names directly. Then
    // go to the project's own screen, which is where the change is visible.
    onSuccess: (project) => {
      void queryClient.invalidateQueries({ queryKey: ['projects'] })
      void queryClient.invalidateQueries({ queryKey: ['project', project.name] })
      toast.add({
        title: props.mode === 'edit' ? 'Project updated' : 'Project added',
        description: `${project.name} is ready to deploy from.`,
        type: 'success',
      })
      void navigate({ to: '/projects/$name', params: { name: project.name } })
    },
  })

  // Deleting is offered only by the editor, so this mutation is rendered only
  // there. On success the entry is dropped from the cache rather than
  // invalidated: an invalidate refetches, which answers 404 for an entry the
  // user just deleted, and a project later created under the same name would
  // otherwise mount its editor seeded from the removed entry.
  const remove = useMutation({
    mutationFn: (name: string) => api.removeProject(name),
    onSuccess: (_removed, name) => {
      void queryClient.invalidateQueries({ queryKey: ['projects'] })
      queryClient.removeQueries({ queryKey: ['project', name] })
      toast.add({
        title: 'Project deleted',
        description: `${name} was removed. Deployments already created from it keep running.`,
        type: 'success',
      })
      void navigate({ to: '/' })
    },
  })

  const [confirmingDelete, setConfirmingDelete] = useState(false)

  const onSubmit = (event: FormEvent<HTMLFormElement>) => {
    event.preventDefault()
    if (invalid || save.isPending) return

    const body: ProjectWrite = {
      name: initial?.name ?? trimmedName,
      url: url.trim(),
    }

    // A block travels only when it declares something: an omitted block clears
    // the override, so an empty one must not be sent.
    const build: Build = {}
    if (buildBefore.value !== undefined) build.before = buildBefore.value
    if (buildCommand.value !== undefined) build.command = buildCommand.value
    if (build.before !== undefined || build.command !== undefined) body.build = build

    const run: Run = {}
    if (startCommand.value !== undefined) run.command = startCommand.value
    const ports = portsInput.trim() === '' ? undefined : Number(portsInput.trim())
    if (ports !== undefined) run.ports = ports
    // Sent verbatim: the server stores whatever a project declares, and
    // trimming here would rewrite an entry the user did not change.
    if (health !== '') run.health = health
    const env = envFromRows(envRows, { allowEmptyValue: true })
    if (env !== undefined) run.env = env
    if (
      run.command !== undefined ||
      run.ports !== undefined ||
      run.health !== undefined ||
      run.env !== undefined
    ) {
      body.run = run
    }

    // Omit a lifecycle field to inherit the constant; send the explicit boolean
    // otherwise. ttl_days is only meaningful with temporary on, and is omitted
    // when blank so the server's constant (7) applies.
    if (ephemeral !== 'inherit') body.ephemeral = ephemeral === 'on'
    if (temporary !== 'inherit') body.temporary = temporary === 'on'
    if (temporary === 'on' && ttlDaysInput.trim() !== '') {
      body.ttl_days = Number(ttlDaysInput.trim())
    }

    save.mutate(body)
  }

  const submitLabel = props.mode === 'edit' ? 'Save project' : 'Add project'

  return (
    <form onSubmit={onSubmit} className="flex flex-col">
      <Card>
        <CardHeader>
          <CardTitle>{props.mode === 'edit' ? 'Edit project' : 'New project'}</CardTitle>
          <CardDescription>
            A project is a name, a source, and the build, run, and lifecycle
            defaults that make that source deployable. Deployments are created
            from it.
          </CardDescription>
        </CardHeader>

        <CardContent className="flex flex-col gap-5">
          <div className="flex flex-col gap-2">
            <Label htmlFor="project-name">Name</Label>
            <Input
              id="project-name"
              autoComplete="off"
              spellCheck={false}
              value={name}
              readOnly={props.mode === 'edit'}
              className={props.mode === 'edit' ? 'bg-muted' : undefined}
              onChange={(e) => {
                touch('name')
                setName(e.target.value)
              }}
              aria-invalid={shownNameErr !== undefined}
              aria-describedby={
                shownNameErr !== undefined ? 'name-hint name-error' : 'name-hint'
              }
            />
            <p id="name-hint" className="text-sm text-muted-foreground">
              {props.mode === 'edit' ? (
                <>
                  A project&apos;s name is its identity. It labels the node, keys the
                  release directory, and cannot be changed — create a new project
                  instead.
                </>
              ) : (
                <>A single path segment, unique among projects.</>
              )}
            </p>
            {shownNameErr !== undefined && (
              <FieldError id="name-error">{shownNameErr}</FieldError>
            )}
          </div>

          <div className="flex flex-col gap-2">
            <Label htmlFor="project-url">Source URL</Label>
            <Input
              id="project-url"
              className="font-mono"
              placeholder="git@github.com:example/app.git"
              autoComplete="off"
              spellCheck={false}
              value={url}
              onChange={(e) => {
                touch('url')
                setUrl(e.target.value)
              }}
              aria-invalid={shownUrlErr !== undefined}
              aria-describedby={
                shownUrlErr !== undefined ? 'url-hint url-error' : 'url-hint'
              }
            />
            <p id="url-hint" className="text-sm text-muted-foreground">
              A clone URL. It is not fetched when the project is saved, so an
              unreachable remote is accepted here and fails later, at a deploy.
            </p>
            {shownUrlErr !== undefined && (
              <FieldError id="url-error">{shownUrlErr}</FieldError>
            )}
          </div>

          <div className="flex flex-col gap-2">
            <Label htmlFor="project-build-before">Build before (optional)</Label>
            <Textarea
              id="project-build-before"
              className="font-mono"
              placeholder="npm ci"
              autoComplete="off"
              spellCheck={false}
              value={buildBefore.text}
              onChange={(e) => buildBefore.onChange(e.target.value)}
              aria-describedby={
                buildBefore.spaced
                  ? 'build-before-hint build-before-caveat'
                  : 'build-before-hint'
              }
            />
            <BuildCommandHelp
              id="build-before-hint"
              subject="build before"
              lead={
                <>
                  A single argv run once before the build command — not a list
                  of commands.
                </>
              }
              note="Left empty, no step runs first."
            />
            <ArgvCaveat
              id="build-before-caveat"
              field={buildBefore}
            />
          </div>

          <div className="flex flex-col gap-2">
            <Label htmlFor="project-build-command">Build command (optional)</Label>
            <Textarea
              id="project-build-command"
              className="font-mono"
              placeholder="npm run build"
              autoComplete="off"
              spellCheck={false}
              value={buildCommand.text}
              onChange={(e) => buildCommand.onChange(e.target.value)}
              aria-describedby={
                buildCommand.spaced
                  ? 'build-command-hint build-command-caveat'
                  : 'build-command-hint'
              }
            />
            <BuildCommandHelp
              id="build-command-hint"
              subject="build command"
              note="Left empty, no build step runs."
            />
            <ArgvCaveat id="build-command-caveat" field={buildCommand} />
          </div>

          <div className="flex flex-col gap-2">
            <Label htmlFor="project-start-command">Start command (optional)</Label>
            <Textarea
              id="project-start-command"
              className="font-mono"
              placeholder="npm start"
              autoComplete="off"
              spellCheck={false}
              value={startCommand.text}
              onChange={(e) => {
                touch('start')
                startCommand.onChange(e.target.value)
              }}
              aria-invalid={shownStartErr !== undefined}
              aria-describedby={`start-hint${
                shownStartErr !== undefined ? ' start-error' : ''
              }${startCommand.spaced ? ' start-caveat' : ''}`}
            />
            <RunCommandHelp
              id="start-hint"
              subject="start command"
              note="Required. The one process systemd starts."
            />
            {shownStartErr !== undefined && (
              <FieldError id="start-error">{shownStartErr}</FieldError>
            )}
            <ArgvCaveat id="start-caveat" field={startCommand} />
          </div>

          <div className="flex flex-col gap-2">
            <Label htmlFor="project-ports">Ports (optional)</Label>
            <Input
              id="project-ports"
              type="number"
              min={0}
              step={1}
              inputMode="numeric"
              className="w-32"
              value={portsInput}
              onChange={(e) => {
                touch('ports')
                setPortsInput(e.target.value)
              }}
              aria-invalid={shownPortsErr !== undefined}
              aria-describedby={
                shownPortsErr !== undefined ? 'ports-hint ports-error' : 'ports-hint'
              }
            />
            <p id="ports-hint" className="text-sm text-muted-foreground">
              A whole number of ports the deployment needs, zero or more. Left
              empty (or zero), the host default is used.
            </p>
            {shownPortsErr !== undefined && (
              <FieldError id="ports-error">{shownPortsErr}</FieldError>
            )}
          </div>

          <div className="flex flex-col gap-2">
            <Label htmlFor="project-health">Health path (optional)</Label>
            <Input
              id="project-health"
              className="font-mono"
              placeholder="/"
              autoComplete="off"
              spellCheck={false}
              value={health}
              onChange={(e) => setHealth(e.target.value)}
              aria-describedby="health-hint"
            />
            <p id="health-hint" className="text-sm text-muted-foreground">
              The path the readiness probe requests before the deployment is
              called live. Left empty, the host default is used.
            </p>
          </div>

          <EnvRows
            rows={envRows}
            onAdd={addEnvRow}
            onChange={updateEnvRow}
            onRemove={removeEnvRow}
            id="project-env-label"
            hintId="project-env-hint"
            allowEmptyValue
            hint="Non-secret variables merged into the deployment's application unit. A row with no name is left out; a name with an empty value sets that variable to empty. With no rows at all, the host default environment is used. These values are not secret: they are stored with the project and read back by the API."
          />

          <LifecycleField
            id="project-ephemeral"
            label="Ephemeral node"
            value={ephemeral}
            onChange={setEphemeral}
            inheritLabel="Inherit the default (on)"
            hint="Whether the node is registered as ephemeral, so control reaps it when it goes offline. Inherit means the constant: on."
          />

          <div className="flex flex-col gap-2">
            <LifecycleField
              id="project-temporary"
              label="Temporary"
              value={temporary}
              onChange={setTemporary}
              inheritLabel="Inherit the default (off)"
              hint="Whether a deployment expires on a deadline and is stopped automatically. Inherit means the constant: off."
            />
            {temporary === 'on' && (
              <div className="ml-0 flex flex-col gap-1">
                <Label htmlFor="project-ttl">Expires after (days)</Label>
                <Input
                  id="project-ttl"
                  type="number"
                  min={0}
                  step={1}
                  inputMode="numeric"
                  className="w-32"
                  value={ttlDaysInput}
                  onChange={(e) => {
                    touch('ttl')
                    setTtlDaysInput(e.target.value)
                  }}
                  aria-invalid={shownTtlErr !== undefined}
                  aria-describedby={
                    shownTtlErr !== undefined ? 'ttl-hint ttl-error' : 'ttl-hint'
                  }
                />
                <p id="ttl-hint" className="text-sm text-muted-foreground">
                  A whole number of days, zero or more. Zero or empty means the
                  constant, 7. Negative is refused.
                </p>
                {shownTtlErr !== undefined && (
                  <FieldError id="ttl-error">{shownTtlErr}</FieldError>
                )}
              </div>
            )}
          </div>
        </CardContent>

        <CardFooter className="flex-col items-stretch gap-3">
          {save.isError && (
            <Alert variant="destructive">
              <AlertTitle>
                {props.mode === 'edit'
                  ? 'Could not save the project'
                  : 'Could not add the project'}
              </AlertTitle>
              <AlertDescription>{errorMessage(save.error)}</AlertDescription>
            </Alert>
          )}
          {remove.isError && (
            <Alert variant="destructive">
              <AlertTitle>Could not delete the project</AlertTitle>
              <AlertDescription>{errorMessage(remove.error)}</AlertDescription>
            </Alert>
          )}
          <div className="flex items-center justify-between gap-2">
            <div className="flex items-center gap-2">
              <Button type="submit" disabled={invalid || save.isPending}>
                {save.isPending && <LoaderCircleIcon className="animate-spin" />}
                {submitLabel}
              </Button>
              {/* A link that looks like a button, rather than Button's `render`:
                  Base UI's Button would take the link role away from the anchor.
                  Cancel returns where the form was opened from: the project's
                  own screen on edit, the list on create. */}
              {props.mode === 'edit' ? (
                <Link
                  to="/projects/$name"
                  params={{ name: props.initial.name }}
                  className={buttonVariants({ variant: 'outline' })}
                >
                  Cancel
                </Link>
              ) : (
                <Link to="/projects" className={buttonVariants({ variant: 'outline' })}>
                  Cancel
                </Link>
              )}
            </div>
            {/* Edit only: there is nothing to remove on a create. It sits on
                the right so it is out of the way of the primary action. */}
            {props.mode === 'edit' && (
              <Button
                type="button"
                variant="destructive"
                onClick={() => setConfirmingDelete(true)}
              >
                Delete project
              </Button>
            )}
          </div>
        </CardFooter>
      </Card>

      <ConfirmDialog
        open={confirmingDelete}
        onOpenChange={setConfirmingDelete}
        title="Delete project"
        description={
          <>
            Delete <strong>{initial?.name}</strong>? Deployments already created
            from it keep running and keep being polled, because each one carries
            the source it was built from. The project is only the recipe a new
            deployment is created from.
          </>
        }
        confirmLabel="Delete"
        onConfirm={() => {
          if (initial !== undefined) {
            remove.mutate(initial.name, {
              onSettled: () => setConfirmingDelete(false),
            })
          }
        }}
        pending={remove.isPending}
      />
    </form>
  )
}

/** The tri-state lifecycle control. A checkbox could not express "inherit" as
 * distinct from a pinned value, so this is a three-choice select. */
function LifecycleField({
  id,
  label,
  value,
  onChange,
  inheritLabel,
  hint,
}: {
  id: string
  label: string
  value: Tri
  onChange: (value: Tri) => void
  inheritLabel: string
  hint: string
}) {
  return (
    <div className="flex flex-col gap-2">
      <Label htmlFor={id}>{label}</Label>
      <Select value={value} onValueChange={(v) => onChange(toTri(v))}>
        <SelectTrigger id={id} className="w-full" aria-describedby={`${id}-hint`}>
          <SelectValue />
        </SelectTrigger>
        <SelectContent>
          <SelectItem value="inherit">{inheritLabel}</SelectItem>
          <SelectItem value="on">Always on</SelectItem>
          <SelectItem value="off">Always off</SelectItem>
        </SelectContent>
      </Select>
      <p id={`${id}-hint`} className="text-sm text-muted-foreground">
        {hint}
      </p>
    </div>
  )
}

/**
 * What a command field says when the entry it loaded carries an argument that
 * itself contains whitespace — `["/bin/sh","-c","… && …"]` is the documented
 * escape hatch for a package in a monorepo, and the text-area editor cannot
 * express it. While the field is untouched the loaded argv is used verbatim, so
 * the note is a caution; once it is edited the text's rule applies and the
 * argument is gone, so the note becomes the error it is. Neither blocks the
 * save: rewriting a command on purpose is allowed.
 */
function ArgvCaveat({ id, field }: { id: string; field: ReturnType<typeof useArgv> }) {
  if (!field.spaced) return null
  return (
    <p
      id={id}
      role={field.untouched ? undefined : 'alert'}
      className={field.untouched ? 'text-sm text-warning' : 'text-sm text-destructive'}
    >
      {field.untouched ? (
        <>
          This command has an argument containing spaces, and is stored as one
          argument. It is kept exactly as it is; editing this field splits it on
          spaces, and that argument would not survive.
        </>
      ) : (
        <>
          This field will be saved split on spaces, so the argument that
          contained spaces is gone. Paste the original command back, or edit
          the project over the API.
        </>
      )}
    </p>
  )
}

function FieldError({ id, children }: { id: string; children: ReactNode }) {
  return (
    <p id={id} role="alert" className="text-sm text-destructive">
      {children}
    </p>
  )
}
