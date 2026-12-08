import { createRoute } from '@tanstack/react-router'
import { rootRoute } from './__root'

export function NewDeployment() {
  return null
}

export const newRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: '/new',
  component: NewDeployment,
})
