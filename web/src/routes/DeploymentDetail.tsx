import { createRoute } from '@tanstack/react-router'
import { rootRoute } from './__root'

export function DeploymentDetail() {
  return null
}

export const deploymentRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: '/d/$name',
  component: DeploymentDetail,
})
