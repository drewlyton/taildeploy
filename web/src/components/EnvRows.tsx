import { PlusIcon, XIcon } from 'lucide-react'
import { envRowError } from '../lib/env'
import type { EnvRow } from '../lib/env'
import { Button } from './ui/button'
import { Input } from './ui/input'
import { Label } from './ui/label'

interface EnvRowsProps {
  /** The rows, in display order. Ids come from the caller so a remove does not
   * renumber the rows and move focus with them. */
  rows: EnvRow[]
  onAdd: () => void
  onChange: (id: number, patch: Partial<Omit<EnvRow, 'id'>>) => void
  onRemove: (id: number) => void
  /** The group's base id: the <Label>'s id, and the group's aria-labelledby. */
  id: string
  /** The hint paragraph's id, and the group's aria-describedby. */
  hintId: string
  /** The explanatory sentence under the rows. The caller owns the wording
   * because what an empty value falls back to depends on the form. */
  hint: string
  /** Whether a row may declare an empty value. The project form allows it (a
   * project write replaces `run.env` wholesale, so an empty value is how a key
   * is kept with nothing in it); the deployment create form does not (there a
   * blank value means "leave this key to the project"). See EnvOptions. */
  allowEmptyValue?: boolean
}

/**
 * The environment editor: one name/value row per variable, with the project's
 * fallback stated underneath. Controlled — the caller owns the rows and their
 * validation aggregate, so the same editor serves any form that sends `run.env`.
 */
export function EnvRows({
  rows,
  onAdd,
  onChange,
  onRemove,
  id,
  hintId,
  hint,
  allowEmptyValue = false,
}: EnvRowsProps) {
  // The caller needs an aggregate to disable submit; each row needs its own
  // message. Both read the same rule, so recomputing here cannot disagree.
  const errors = rows.map((row) => envRowError(row, rows, { allowEmptyValue }))

  return (
    <div className="flex flex-col gap-2">
      <Label id={id}>Environment variables (optional)</Label>
      <div
        role="group"
        aria-labelledby={id}
        aria-describedby={hintId}
        className="flex flex-col gap-3"
      >
        {rows.length > 0 && (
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
            {rows.map((row, i) => {
              const error = errors[i]
              const errorId = `${id}-error-${row.id}`
              return (
                <div key={row.id} className="flex flex-col gap-1">
                  <div className="grid grid-cols-[1fr_1fr_auto] items-center gap-2">
                    <Input
                      className="font-mono"
                      placeholder="APP_ENV"
                      autoComplete="off"
                      spellCheck={false}
                      value={row.key}
                      onChange={(e) => onChange(row.id, { key: e.target.value })}
                      aria-label={`Environment variable ${i + 1} name`}
                      aria-invalid={error !== undefined}
                      aria-describedby={error !== undefined ? errorId : undefined}
                    />
                    <Input
                      className="font-mono"
                      placeholder="staging"
                      autoComplete="off"
                      spellCheck={false}
                      value={row.value}
                      onChange={(e) => onChange(row.id, { value: e.target.value })}
                      aria-label={`Environment variable ${i + 1} value`}
                      aria-invalid={error !== undefined}
                      aria-describedby={error !== undefined ? errorId : undefined}
                    />
                    <Button
                      type="button"
                      variant="ghost"
                      size="icon"
                      aria-label={`Remove environment variable ${i + 1}`}
                      onClick={() => onRemove(row.id)}
                    >
                      <XIcon />
                    </Button>
                  </div>
                  {error !== undefined && (
                    <p id={errorId} role="alert" className="text-sm text-destructive">
                      {error}
                    </p>
                  )}
                </div>
              )
            })}
          </div>
        )}
        <div>
          <Button type="button" variant="outline" size="sm" onClick={onAdd}>
            <PlusIcon />
            Add variable
          </Button>
        </div>
      </div>
      <p id={hintId} className="text-sm text-muted-foreground">
        {hint}
      </p>
    </div>
  )
}
