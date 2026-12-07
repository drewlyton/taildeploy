import { useEffect, useRef, useState } from 'react'

type Stream = 'app' | 'build'

const MAX_LINES = 2000

/**
 * Follows one stream of a deployment's logs over server-sent events.
 *
 * Follow is on by default but toggleable: a user who has scrolled back to read
 * something must not be yanked to the bottom by new output.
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
  const pre = useRef<HTMLPreElement | null>(null)

  useEffect(() => {
    setLines([])
    const source = new EventSource(
      `/api/deployments/${encodeURIComponent(name)}/logs?stream=${stream}&follow=1&tail=200`,
    )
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
    <div>
      <div className="log-head">
        <h3>{title}</h3>
        <span className="spacer" />
        <label className="muted mono">
          <input
            type="checkbox"
            checked={follow}
            onChange={(e) => setFollow(e.target.checked)}
          />{' '}
          follow
        </label>
      </div>
      <pre className="log" ref={pre}>
        {lines.length === 0 ? (
          <span className="log-empty">no output yet</span>
        ) : (
          lines.join('\n')
        )}
      </pre>
    </div>
  )
}
