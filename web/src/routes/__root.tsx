import { createRootRoute } from '@tanstack/react-router'
import { AppLayout } from '../App'

/** The root route renders the shell once; every screen renders in its outlet. */
export const rootRoute = createRootRoute({ component: AppLayout })
