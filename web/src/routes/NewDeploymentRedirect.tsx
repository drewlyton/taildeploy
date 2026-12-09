import { createRoute, redirect } from '@tanstack/react-router'
import { rootRoute } from './__root'

/**
 * `/new` was the create form's route before the form became a dialog. Nothing
 * links here any more — the **New deployment** button opens the modal — but the
 * URL was live, so it redirects to the deployments list rather than 404ing.
 */
export const newRedirectRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: '/new',
  beforeLoad: () => {
    throw redirect({ to: '/' })
  },
})
