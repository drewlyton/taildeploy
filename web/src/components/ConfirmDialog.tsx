import type { ReactNode } from 'react'
import { LoaderCircleIcon } from 'lucide-react'
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from './ui/dialog'
import { Button } from './ui/button'

interface Props {
  open: boolean
  onOpenChange: (open: boolean) => void
  title: string
  /** Copy that names the thing about to be acted on. */
  description: ReactNode
  confirmLabel: string
  /** The confirm button's style. Destructive by default; a non-destructive
   * action like Resume passes "default" so it does not borrow the destructive
   * accent. */
  confirmVariant?: 'default' | 'destructive'
  onConfirm: () => void
  pending?: boolean
}

/**
 * A modal that confirms an action before it is taken. It is a real dialog, so
 * it traps focus and is dismissible with Escape, and the body names the
 * deployment — the rule from docs/06-ui.md is that a confirmation names the
 * subject. Destructive actions are the common case, but Resume reuses it.
 */
export function ConfirmDialog({
  open,
  onOpenChange,
  title,
  description,
  confirmLabel,
  confirmVariant = 'destructive',
  onConfirm,
  pending = false,
}: Props) {
  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent>
        <DialogHeader>
          <DialogTitle>{title}</DialogTitle>
          <DialogDescription>{description}</DialogDescription>
        </DialogHeader>
        <DialogFooter>
          <Button
            type="button"
            variant="outline"
            disabled={pending}
            onClick={() => onOpenChange(false)}
          >
            Cancel
          </Button>
          <Button type="button" variant={confirmVariant} disabled={pending} onClick={onConfirm}>
            {pending && <LoaderCircleIcon className="animate-spin" />}
            {confirmLabel}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  )
}
