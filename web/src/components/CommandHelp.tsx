import { useState } from 'react'
import type { ReactNode } from 'react'
import { ChevronRightIcon } from 'lucide-react'
import { cn } from '../lib/utils'
import {
  Collapsible,
  CollapsibleContent,
  CollapsibleTrigger,
} from './ui/collapsible'

/*
 * Help text for the command fields. See docs/04-config.md ("Placeholders") and
 * docs/06-ui.md.
 *
 * The copy is long -- the argv rule, where a command runs, and the whole
 * substitution-variable table -- so it is folded behind a "Help" disclosure and
 * only a one-line note stays on screen. The two forms that edit a command (the
 * project editor and the deployment dialog) share this module, so a command
 * reads the same wherever it is set. The variable list is the one in
 * docs/04-config.md; if that table changes, this one must too.
 */

/** An inline `${NAME}` token, set apart from the surrounding prose. */
function V({ children }: { children: ReactNode }) {
  return <code className="font-mono text-foreground">{children}</code>
}

/** The argv rule every command field states. */
function ArgvFormat() {
  return (
    <p>
      An argv, not a shell string: one token per argument, separated by spaces
      or line breaks. Quoting, pipes, and globs do not work.
    </p>
  )
}

/** The variables the reconciler substitutes into `run.command`, in the order
 * docs/04-config.md lists them. */
const RUN_VARS: Array<{ token: string; meaning: ReactNode }> = [
  {
    token: '${PORT0} … ${PORTn-1}, ${PORT}',
    meaning: (
      <>
        The deployment's port block, allocated once and reused by every release.{' '}
        <V>{'${PORT}'}</V> is an alias for <V>{'${PORT0}'}</V>.
      </>
    ),
  },
  {
    token: '${DATA}',
    meaning: (
      <>
        A data directory for this deployment. It is separate from the checkout
        and survives every release.
      </>
    ),
  },
  {
    token: '${PUBLIC_URL}',
    meaning: (
      <>
        The deployment's URL on your tailnet, read from the node. Empty until
        the node reports it.
      </>
    ),
  },
  {
    token: '${RELEASE}',
    meaning: (
      <>
        The release root: the checkout's parent, where a build's{' '}
        <V>-o ../…</V> output lands.
      </>
    ),
  },
  {
    token: '${SRC}',
    meaning: <>The checkout itself, the directory the build ran in.</>,
  },
]

/** The collapsible "Help" a command field's long copy lives in. `subject` names
 * the field for the trigger's accessible label, so the page's several Help
 * buttons are told apart. */
function Help({ subject, children }: { subject: string; children: ReactNode }) {
  const [open, setOpen] = useState(false)
  return (
    <Collapsible open={open} onOpenChange={setOpen}>
      <CollapsibleTrigger
        aria-label={`Help: ${subject}`}
        className="flex w-fit items-center gap-1 rounded-sm text-sm text-muted-foreground outline-none transition-colors hover:text-foreground focus-visible:ring-2 focus-visible:ring-ring/50"
      >
        <ChevronRightIcon
          className={cn('size-3.5 transition-transform', open && 'rotate-90')}
        />
        Help
      </CollapsibleTrigger>
      <CollapsibleContent className="pt-1.5">
        <div className="flex flex-col gap-1.5 border-l border-border pl-3">
          {children}
        </div>
      </CollapsibleContent>
    </Collapsible>
  )
}

/**
 * Help for a build field. The command runs in the checkout and inherits the
 * daemon's environment; it is the one place a placeholder is *not* expanded, so
 * the copy says so rather than implying the variables are available.
 */
export function BuildCommandHelp({
  id,
  subject,
  note,
  lead,
}: {
  id: string
  subject: string
  /** The one line shown under the field, always visible. */
  note: string
  /** An extra first line, for the field that has a rule of its own. */
  lead?: ReactNode
}) {
  return (
    <div id={id} className="flex flex-col gap-2 text-sm text-muted-foreground">
      <p>{note}</p>
      <Help subject={subject}>
        {lead !== undefined && <p>{lead}</p>}
        <ArgvFormat />
        <p>
          Runs in the checkout, with the checkout as its working directory. A
          build writes what it produces into <V>..</V>, the release root, which
          the start command can then reach as <V>{'${RELEASE}/…'}</V>.
        </p>
        <p>
          Substitution variables are expanded in the start command only, so{' '}
          <V>{'${…}'}</V> stays literal here.
        </p>
      </Help>
    </div>
  )
}

/**
 * Help for the one command systemd runs, at start. It is the field that takes
 * the substitution variables, and its first token is never resolved against the
 * working directory, so both are spelled out.
 */
export function RunCommandHelp({
  id,
  subject,
  note,
}: {
  id: string
  subject: string
  /** The one line shown under the field, always visible. */
  note: string
}) {
  return (
    <div id={id} className="flex flex-col gap-2 text-sm text-muted-foreground">
      <p>{note}</p>
      <Help subject={subject}>
        <ArgvFormat />
        <p>
          This is the one command systemd runs, so its first token must be an
          absolute path, a bare name on <V>PATH</V>, or a variable below that
          expands to an absolute path. systemd never resolves it against the
          working directory.
        </p>
        <div className="flex flex-col gap-1">
          <p className="text-foreground">Substitution variables</p>
          <ul className="flex list-none flex-col gap-1.5">
            {RUN_VARS.map((v) => (
              <li key={v.token} className="flex flex-col gap-0.5">
                <code className="font-mono text-foreground">{v.token}</code>
                <span>{v.meaning}</span>
              </li>
            ))}
            <li className="flex flex-col gap-0.5">
              <code className="font-mono text-foreground">{'${NAME}'}</code>
              <span>Any name you declare in the environment.</span>
            </li>
          </ul>
          <p>
            A name the variables do not define is left as written, so a literal{' '}
            <V>{'${FOO}'}</V> your application understands survives.
          </p>
        </div>
      </Help>
    </div>
  )
}
