import { useState } from 'react'

interface Props {
  label: string
  /** Shown in the confirmation, naming what is about to be acted on. */
  subject: string
  className?: string
  disabled?: boolean
  onConfirm: () => void
}

/** Two-step button for anything destructive. The confirmation names the subject. */
export function ConfirmButton({ label, subject, className, disabled, onConfirm }: Props) {
  const [armed, setArmed] = useState(false)
  const cls = className ?? 'btn'

  if (!armed) {
    return (
      <button type="button" className={cls} disabled={disabled} onClick={() => setArmed(true)}>
        {label}
      </button>
    )
  }

  return (
    <span className="actions">
      <button
        type="button"
        className={cls}
        onClick={() => {
          setArmed(false)
          onConfirm()
        }}
      >
        {label} “{subject}”?
      </button>
      <button type="button" className="btn" onClick={() => setArmed(false)}>
        Cancel
      </button>
    </span>
  )
}
