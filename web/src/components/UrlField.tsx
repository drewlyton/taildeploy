import { useState } from 'react'

/**
 * The URL is the object of value, so copy and open are each one gesture and
 * neither is buried. The value is selectable even where the clipboard API is
 * unavailable.
 */
export function UrlField({ url }: { url: string }) {
  const [copied, setCopied] = useState(false)

  if (url === '') {
    return (
      <span className="muted">
        Waiting for the node to report a URL. If this does not resolve, the node
        did not come up — usually a rejected auth key.
      </span>
    )
  }

  const copy = () => {
    void navigator.clipboard
      .writeText(url)
      .then(() => {
        setCopied(true)
        window.setTimeout(() => setCopied(false), 1500)
      })
      .catch(() => {
        // Clipboard permission is not guaranteed. The value stays selectable.
      })
  }

  return (
    <div className="url-field">
      <span className="url-value">{url}</span>
      <button type="button" className="btn" onClick={copy}>
        {copied ? 'Copied' : 'Copy'}
      </button>
      <a className="btn" href={url} target="_blank" rel="noreferrer">
        Open
      </a>
    </div>
  )
}
