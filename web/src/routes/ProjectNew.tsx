import { Link, createRoute } from '@tanstack/react-router'
import { rootRoute } from './__root'
import { ProjectForm } from '../components/ProjectForm'

/** The create route: the shared form in create mode. The entry's name is the
 * only field an edit cannot change, so it is editable here and read-only on
 * `/projects/$name/edit`. */
export function ProjectNew() {
  return (
    <div className="mx-auto flex w-full max-w-2xl flex-col gap-4">
      <Link
        to="/projects"
        className="w-fit text-sm text-muted-foreground transition-colors hover:text-foreground"
      >
        ← Projects
      </Link>
      <ProjectForm mode="create" />
    </div>
  )
}

export const projectNewRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: '/projects/new',
  component: ProjectNew,
})
