import { useMemo, useRef, useState } from 'react'
import { SearchIcon, XIcon } from 'lucide-react'
import { Input } from './ui/input'
import { cn } from '../lib/utils'

/** A real repository has thousands of heads, so only this many matches are
 * rendered at once. Filtering stays in memory over the full list, which is
 * fast, and the list is a virtual-height scroll rather than a page. */
const VISIBLE = 200

interface Props {
  id: string
  refs: string[]
  defaultBranch?: string
  value: string
  onChange: (value: string) => void
  loading?: boolean
  disabled?: boolean
}

/**
 * A searchable ref picker. Left empty the API uses the repo's default branch,
 * which is the first, always-available choice. The dropdown is absolutely
 * positioned, so opening it never reflows the form.
 */
export function RefCombobox({
  id,
  refs,
  defaultBranch,
  value,
  onChange,
  loading = false,
  disabled = false,
}: Props) {
  const [open, setOpen] = useState(false)
  const [query, setQuery] = useState(value)
  const [highlight, setHighlight] = useState(0)
  const root = useRef<HTMLDivElement | null>(null)
  const listId = `${id}-listbox`

  const matches = useMemo(() => {
    const needle = query.trim().toLowerCase()
    if (needle === '') return refs
    return refs.filter((r) => r.toLowerCase().includes(needle))
  }, [refs, query])

  const shown = matches.slice(0, VISIBLE)
  const canOpen = !disabled && !loading && refs.length > 0

  const choose = (ref: string) => {
    // The API treats an empty branch as "use the default", so "default" is
    // represented by the empty string, not by the ref's name.
    onChange(ref)
    setQuery(ref)
    setOpen(false)
  }

  const clear = () => {
    onChange('')
    setQuery('')
    setOpen(false)
  }

  const onInput = (text: string) => {
    setQuery(text)
    setOpen(true)
    setHighlight(0)
    // Editing after choosing means the choice is no longer what is typed.
    if (value !== '') onChange('')
  }

  // Keyboard highlight covers the "Default branch" row as index 0 and the
  // visible refs from index 1, so the default is reachable by keyboard too.
  const onKeyDown = (e: React.KeyboardEvent<HTMLInputElement>) => {
    if (e.key === 'ArrowDown') {
      e.preventDefault()
      if (!open) {
        setHighlight(0)
        setOpen(true)
      } else {
        setHighlight((h) => Math.min(h + 1, shown.length))
      }
    } else if (e.key === 'ArrowUp') {
      e.preventDefault()
      setHighlight((h) => Math.max(h - 1, 0))
    } else if (e.key === 'Enter') {
      if (!open) return
      e.preventDefault()
      if (highlight === 0) clear()
      else {
        const ref = shown[highlight - 1]
        if (ref !== undefined) choose(ref)
      }
    } else if (e.key === 'Escape') {
      setOpen(false)
    }
  }

  // Close when focus or a click leaves the combobox.
  const onBlur = (e: React.FocusEvent<HTMLDivElement>) => {
    if (!root.current?.contains(e.relatedTarget as Node)) setOpen(false)
  }

  return (
    <div ref={root} className="relative" onBlur={onBlur}>
      <div className="relative">
        <SearchIcon className="pointer-events-none absolute left-3 top-1/2 size-4 -translate-y-1/2 text-muted-foreground" />
        <Input
          id={id}
          role="combobox"
          aria-expanded={open}
          aria-controls={listId}
          aria-autocomplete="list"
          aria-activedescendant={
            open && canOpen ? `${id}-opt-${highlight}` : undefined
          }
          className="pl-9 pr-9"
          placeholder={disabled ? 'Choose a repository first' : 'Filter branches…'}
          autoComplete="off"
          spellCheck={false}
          disabled={disabled}
          value={query}
          onChange={(e) => onInput(e.target.value)}
          onFocus={() => {
            if (canOpen) setOpen(true)
          }}
          onKeyDown={onKeyDown}
        />
        {query !== '' && !disabled && (
          <button
            type="button"
            aria-label="Clear branch"
            className="absolute right-2 top-1/2 -translate-y-1/2 rounded-sm p-1 text-muted-foreground hover:text-foreground"
            onClick={clear}
          >
            <XIcon className="size-3.5" />
          </button>
        )}
      </div>

      {open && canOpen && (
        <div className="absolute z-30 mt-1 w-full overflow-hidden rounded-md border border-border bg-popover text-popover-foreground shadow-md">
          <ul id={listId} role="listbox" aria-label="Branches" className="max-h-64 overflow-y-auto p-1">
            <li
              id={`${id}-opt-0`}
              role="option"
              aria-selected={value === ''}
              className={cn(
                'cursor-pointer rounded-sm px-2 py-1.5 text-sm',
                highlight === 0
                  ? 'bg-accent text-accent-foreground'
                  : 'hover:bg-accent',
              )}
              onMouseEnter={() => setHighlight(0)}
              onMouseDown={(e) => {
                e.preventDefault()
                clear()
              }}
            >
              Default branch
              {defaultBranch !== undefined && (
                <span className="ml-2 font-mono text-xs text-muted-foreground">
                  {defaultBranch}
                </span>
              )}
            </li>
            {shown.map((ref, i) => (
              <li
                key={ref}
                id={`${id}-opt-${i + 1}`}
                role="option"
                aria-selected={ref === value}
                className={cn(
                  'cursor-pointer rounded-sm px-2 py-1.5 font-mono text-sm',
                  i + 1 === highlight
                    ? 'bg-accent text-accent-foreground'
                    : 'hover:bg-accent',
                )}
                onMouseEnter={() => setHighlight(i + 1)}
                onMouseDown={(e) => {
                  e.preventDefault()
                  choose(ref)
                }}
              >
                {ref}
              </li>
            ))}
            {shown.length === 0 && (
              <li className="px-2 py-1.5 text-sm text-muted-foreground">No branches match.</li>
            )}
          </ul>
          {matches.length > shown.length && (
            <div className="border-t border-border px-3 py-1.5 text-xs text-muted-foreground">
              Showing {shown.length} of {matches.length}. Keep typing to narrow.
            </div>
          )}
        </div>
      )}
    </div>
  )
}
