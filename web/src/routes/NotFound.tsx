import { Link } from '@tanstack/react-router'
import { Button } from '../components/ui/button'

export function NotFound() {
  return (
    <div className="mx-auto mt-16 max-w-md text-center">
      <h1 className="text-xl font-semibold">Nothing here</h1>
      <p className="mt-2 text-sm text-muted-foreground">
        That page does not exist.
      </p>
      <Button asChild className="mt-6">
        <Link to="/">Back to deployments</Link>
      </Button>
    </div>
  )
}
