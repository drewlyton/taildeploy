import { Link } from '@tanstack/react-router'
import { buttonVariants } from '../components/ui/button'

/**
 * The 404 screen. The "back" control is a link, not a Button: Base UI's Button
 * always applies `role="button"`, which would take the link role away from the
 * anchor. So the anchor carries the button's classes instead.
 */
export function NotFound() {
  return (
    <div className="mx-auto mt-16 max-w-md text-center">
      <h1 className="text-xl font-semibold">Nothing here</h1>
      <p className="mt-2 text-sm text-muted-foreground">
        That page does not exist.
      </p>
      <Link to="/deployments" className={buttonVariants({ className: 'mt-6' })}>
        Back to deployments
      </Link>
    </div>
  )
}
