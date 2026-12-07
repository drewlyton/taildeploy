import { useEffect } from 'react'
import { useQueryClient } from '@tanstack/react-query'

/**
 * Subscribes to the API's event stream and invalidates cached queries.
 *
 * Events are a notification, not the truth: the contract in docs/05-api.md is
 * that a client may treat any event as "refetch now" and be correct, and must
 * converge if it misses events entirely. That is exactly what this does, which
 * is why it needs no per-deployment bookkeeping.
 */
export function useDeploymentEvents(): void {
  const queryClient = useQueryClient()

  useEffect(() => {
    const source = new EventSource('/api/events')

    const invalidate = () => {
      void queryClient.invalidateQueries({ queryKey: ['deployments'] })
      void queryClient.invalidateQueries({ queryKey: ['deployment'] })
    }

    source.addEventListener('transition', invalidate)
    source.addEventListener('removed', invalidate)

    // EventSource reconnects on its own. Nothing to do on error except let it;
    // the polling fallback in queries.ts covers the gap.
    return () => {
      source.close()
    }
  }, [queryClient])
}

/** One line of a streamed log. */
export interface LogLine {
  text: string
  /** Monotonic within a pane, used as a React key. */
  seq: number
}
