import { cn } from '../lib/utils'
import type { State } from '../api/types'

const LABELS: Record<State, string> = {
  building: 'building',
  starting: 'starting',
  live: 'live',
  failed: 'failed',
  stopped: 'stopped',
}

/** Fixed colours per state, not layout-dependent. */
const STYLES: Record<State, string> = {
  building: 'border-warning/40 bg-warning/15 text-warning',
  starting: 'border-primary/30 bg-primary/10 text-primary',
  live: 'border-success/40 bg-success/15 text-success',
  failed: 'border-destructive/40 bg-destructive/15 text-destructive',
  stopped: 'border-border bg-muted text-muted-foreground',
}

const DOTS: Record<State, string> = {
  building: 'bg-warning',
  starting: 'bg-primary',
  live: 'bg-success',
  failed: 'bg-destructive',
  stopped: 'bg-muted-foreground',
}

/**
 * The state badge. It is a live region, so a transition from `building` to
 * `live` is announced to assistive technology without a focus change.
 *
 * It hugs its label: there is no minimum width, so the chip is the size of the
 * word in it and nothing else.
 */
export function StateBadge({ state, className }: { state: State; className?: string }) {
  return (
    <span
      role="status"
      aria-live="polite"
      aria-atomic="true"
      className={cn(
        'inline-flex items-center gap-1.5 rounded-md border px-2 py-0.5 text-xs font-medium capitalize tabular',
        STYLES[state],
        className,
      )}
    >
      <span aria-hidden="true" className={cn('size-1.5 rounded-full', DOTS[state])} />
      {LABELS[state]}
    </span>
  )
}
