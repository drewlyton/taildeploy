import type { State } from '../api/types'

const LABELS: Record<State, string> = {
  building: 'building',
  starting: 'starting',
  live: 'live',
  failed: 'failed',
  stopped: 'stopped',
}

/** The state badge, announced to assistive technology when it changes. */
export function StateBadge({ state }: { state: State }) {
  return (
    <span className={`badge badge-${state}`} role="status" aria-live="polite">
      {LABELS[state]}
    </span>
  )
}
