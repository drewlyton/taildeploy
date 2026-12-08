import { createRoute } from '@tanstack/react-router'
import { rootRoute } from './__root'

export function Deployments() {
  return null
}

export const indexRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: '/',
  component: Deployments,
})
