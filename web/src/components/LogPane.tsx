import { useEffect, useRef, useState } from 'react'
import { logStreamUrl } from '../api/client'
import { cn } from '../lib/utils'

type Stream = 'app' | 'build'

const MAX_LINES = 2000

/**
 * Follows one stream of a deployment's logs over server-sent events.
 *
 * Follow is on by default but toggleable: a user who has scrolled back to read
 * something must not be yanked to the bottom by new output. The pane has a
 * fixed height, so switching streams or arriving output never shifts the page.
 */
export function LogPane({
  name,
  stream,
  title,
}: {
  name: string
  stream: Stream
  title: string
}) {
  const [lines, setLines] = useState<string[]>([])
  const [follow, setFollow] = useState(true)
  const [connected, setConnected] = useState(false)
  const pre = useRef<HTMLPreElement | null>(null)
  const opened = useRef(false)

  useEffect(() => {
    setLines([])
    setConnected(false)
    opened.current = false
    const source = new EventSource(logStreamUrl(name, stream))
    source.onopen = () => {
      // EventSource reconnects on its own, and the server replays `tail` on
      // every connect. On a reconnect the replay replaces the buffer rather
      // than appending to it, so a blip cannot duplicate the log.
      if (opened.current) setLines([])
      opened.current = true
      setConnected(true)
    }
    source.onerror = () => setConnected(false)
    source.onmessage = (ev: MessageEvent<string>) => {
      setLines((prev) => {
        const next = prev.concat(ev.data)
        return next.length > MAX_LINES ? next.slice(next.length - MAX_LINES) : next
      })
    }
    return () => {
      source.close()
    }
  }, [name, stream])

  useEffect(() => {
    if (!follow) return
    const el = pre.current
    if (el) el.scrollTop = el.scrollHeight
  }, [lines, follow])

  return (
    <div className="flex min-w-0 flex-col overflow-hidden rounded-lg border border-border">
      <div className="flex items-center gap-2 border-b border-border bg-muted/40 px-3 py-2">
        <h3 className="text-sm font-medium">{title}</h3>
        <span
          className={cn(
            'size-1.5 rounded-full',
            connected ? 'bg-success' : 'bg-muted-foreground',
          )}
          title={connected ? 'streaming' : 'reconnecting'}
          aria-hidden="true"
        />
        <span className="flex-1" />
        <label className="flex cursor-pointer items-center gap-1.5 text-xs text-muted-foreground">
          <input
            type="checkbox"
            checked={follow}
            onChange={(e) => setFollow(e.target.checked)}
          />
          follow
        </label>
      </div>
      <pre
        ref={pre}
        className="h-72 overflow-auto bg-card p-3 text-xs leading-relaxed font-mono whitespace-pre-wrap break-words"
      >
        {lines.length === 0 ? (
          <span className="text-muted-foreground">no output yet</span>
        ) : (
          lines.join('\n')
        )}
      </pre>
    </div>
  )
}
