import { Link, Outlet, useMatchRoute } from '@tanstack/react-router'
import { FolderGit2Icon, LayoutGridIcon, PlusIcon } from 'lucide-react'
import { useDeploymentEvents } from './api/events'
import { useMe } from './api/queries'
import {
  Sidebar,
  SidebarContent,
  SidebarFooter,
  SidebarGroup,
  SidebarGroupContent,
  SidebarInset,
  SidebarMenu,
  SidebarMenuButton,
  SidebarMenuItem,
  SidebarProvider,
  SidebarTrigger,
  useSidebar,
} from './components/ui/sidebar'
import { TooltipProvider } from './components/ui/tooltip'

/**
 * The application shell: a collapsible sidebar and the router's outlet.
 *
 * The event subscription lives here, above every route, so there is exactly one
 * SSE connection for the whole app. Events invalidate queries rather than
 * carrying state, so no screen needs its own connection.
 *
 * The sidebar is `collapsible="icon"`: collapsed it keeps the destinations
 * visible as icons with tooltips, so navigation never needs the mobile Sheet
 * opened to be reachable. The provider writes the open/collapsed choice to a
 * cookie on every toggle, which `initialSidebarOpen` reads back on load.
 *
 * The sidebar carries no header: the destinations are the first thing in it,
 * and the collapse control sits at its foot. The app bar that holds the
 * mobile-Sheet trigger is `md:hidden`, so on a wide viewport -- where the
 * sidebar is a column and never off screen -- there is no bar at all.
 */
export function AppLayout() {
  useDeploymentEvents()
  const me = useMe()

  return (
    <TooltipProvider>
      <SidebarProvider defaultOpen={initialSidebarOpen()}>
        <Sidebar collapsible="icon">
          <SidebarContent>
            <Navigation />
          </SidebarContent>
          <SidebarFooter>
            {/* Identity is only shown when the node injects it. Rendering an
                empty box would imply authentication that is not there. */}
            {me.data?.authenticated === true && (
              <span
                className="truncate px-2 text-sm text-muted-foreground group-data-[collapsible=icon]:hidden"
                title={me.data.name !== '' ? me.data.name : me.data.login}
              >
                {me.data.login}
              </span>
            )}
            {/* The collapse control lives here. Under `md` the sidebar is a
                Sheet instead of a column, so the control that opens it is in
                the app bar below rather than inside the Sheet. */}
            <SidebarTrigger className="hidden md:flex" />
          </SidebarFooter>
        </Sidebar>
        <SidebarInset>
          {/* Narrow viewports only: the sidebar is a Sheet there, and this is
              what opens it. */}
          <header className="sticky top-0 z-40 flex h-14 shrink-0 items-center gap-2 border-b border-border bg-background/90 px-4 backdrop-blur md:hidden">
            <SidebarTrigger className="-ml-1" />
            <span className="text-sm font-semibold tracking-tight">taildeploy</span>
          </header>
          <div className="mx-auto w-full max-w-6xl px-4 py-6">
            <Outlet />
          </div>
        </SidebarInset>
      </SidebarProvider>
    </TooltipProvider>
  )
}

/**
 * The destinations. `isActive` comes from the router rather than the link's
 * own `activeProps`, because the shadcn button needs to know it is active for
 * its styling and its tooltip. `matchRoute` is exact by default, which is what
 * keeps "Deployments" from lighting up on `/new` and `/d/$name`; the Projects
 * entry opts into `fuzzy` so it stays lit across its list, create, and edit
 * routes without any of them spelling the others out.
 */
function Navigation() {
  const matchRoute = useMatchRoute()
  const { isMobile, setOpenMobile } = useSidebar()

  // A link tapped in the mobile Sheet should close the Sheet; on desktop the
  // sidebar stays put.
  const closeOnNavigate = () => {
    if (isMobile) setOpenMobile(false)
  }

  return (
    <SidebarGroup>
      <SidebarGroupContent>
        <SidebarMenu>
          <SidebarMenuItem>
            <SidebarMenuButton
              isActive={matchRoute({ to: '/' }) !== false}
              tooltip="Deployments"
              render={<Link to="/" onClick={closeOnNavigate} />}
            >
              <LayoutGridIcon />
              <span>Deployments</span>
            </SidebarMenuButton>
          </SidebarMenuItem>
          <SidebarMenuItem>
            <SidebarMenuButton
              isActive={matchRoute({ to: '/new' }) !== false}
              tooltip="New deployment"
              render={<Link to="/new" onClick={closeOnNavigate} />}
            >
              <PlusIcon />
              <span>New deployment</span>
            </SidebarMenuButton>
          </SidebarMenuItem>
          <SidebarMenuItem>
            <SidebarMenuButton
              isActive={matchRoute({ to: '/projects', fuzzy: true }) !== false}
              tooltip="Projects"
              render={<Link to="/projects" onClick={closeOnNavigate} />}
            >
              <FolderGit2Icon />
              <span>Projects</span>
            </SidebarMenuButton>
          </SidebarMenuItem>
        </SidebarMenu>
      </SidebarGroupContent>
    </SidebarGroup>
  )
}

/**
 * The provider persists the open/collapsed choice to the `sidebar_state` cookie
 * but never reads it back, because it is written for the SSR case this SPA does
 * not have. Reading it here is what makes the choice survive a reload.
 */
function initialSidebarOpen(): boolean {
  const match = document.cookie.match(/(?:^|;\s*)sidebar_state=(true|false)/)
  return match === null || match[1] === 'true'
}
