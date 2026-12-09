import { useState } from 'react'
import { CheckIcon, CopyIcon, ExternalLinkIcon } from 'lucide-react'
import { Button, buttonVariants } from './ui/button'
import type { State } from '../api/types'

/**
 * The URL is the object of value, so it is the largest thing on the screen and
 * each action is one gesture. While the node has not reported a URL the field
 * says what is happening instead of showing an empty box, because "nothing" and
 * "never coming" look the same otherwise.
 */
export function UrlField({ url, state }: { url: string; state: State }) {
  const [copied, setCopied] = useState(false)

  if (url === '') {
    return (
      <div className="rounded-lg border border-dashed border-border bg-muted/40 px-4 py-3 text-sm text-muted-foreground">
        {waitingMessage(state)}
      </div>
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
        // Clipboard permission is not guaranteed; the value stays selectable.
      })
  }

  return (
    <div className="flex flex-col gap-3 sm:flex-row sm:items-center">
      <a
        href={url}
        target="_blank"
        rel="noreferrer"
        className="min-w-0 flex-1 truncate font-mono text-base font-medium text-primary underline-offset-4 hover:underline sm:text-lg"
        title={url}
      >
        {url}
      </a>
      <div className="flex shrink-0 items-center gap-2">
        <Button type="button" variant="outline" size="sm" onClick={copy}>
          {copied ? <CheckIcon /> : <CopyIcon />}
          {copied ? 'Copied' : 'Copy'}
        </Button>
        {/* A link that looks like a button. Base UI's Button applies
            role="button", which would take the link role away from the anchor. */}
        <a
          href={url}
          target="_blank"
          rel="noreferrer"
          className={buttonVariants({ variant: 'outline', size: 'sm' })}
        >
          <ExternalLinkIcon />
          Open
        </a>
      </div>
    </div>
  )
}

function waitingMessage(state: State): string {
  switch (state) {
    case 'building':
      return 'Building. The URL appears once the build finishes and the node joins the tailnet.'
    case 'starting':
      return 'The application is starting. The node has not reported its URL yet.'
    case 'failed':
      return 'The node never reported a URL. A rejected auth key is the usual cause.'
    case 'stopped':
      return 'This deployment is stopped, so it has no URL while it is down.'
    case 'live':
      return 'The node is live but has not reported a URL yet.'
  }
}
