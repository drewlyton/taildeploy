import { Link, Outlet, useMatchRoute } from '@tanstack/react-router'
import { LayoutGridIcon, PlusIcon } from 'lucide-react'
import { useDeploymentEvents } from './api/events'
import { useMe } from './api/queries'
import { Separator } from './components/ui/separator'
import {
  Sidebar,
  SidebarContent,
  SidebarFooter,
  SidebarGroup,
  SidebarGroupContent,
  SidebarHeader,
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
 * The sidebar is `collapsible="icon"`: collapsed it keeps the two destinations
 * visible as icons with tooltips, so navigation never needs the mobile Sheet
 * opened to be reachable. The provider writes the open/collapsed choice to a
 * cookie on every toggle, which `initialSidebarOpen` reads back on load.
 */
export function AppLayout() {
  useDeploymentEvents()
  const me = useMe()

  return (
    <TooltipProvider>
      <SidebarProvider defaultOpen={initialSidebarOpen()}>
        <Sidebar collapsible="icon">
          <SidebarHeader>
            <div className="flex h-10 items-center gap-2 px-1">
              <span className="flex size-8 shrink-0 items-center justify-center rounded-md bg-sidebar-primary text-sm font-semibold text-sidebar-primary-foreground">
                t
              </span>
              <span className="truncate text-sm font-semibold tracking-tight group-data-[collapsible=icon]:hidden">
                tailsite
              </span>
            </div>
          </SidebarHeader>
          <SidebarContent>
            <Navigation />
          </SidebarContent>
          {/* Identity is only shown when the node injects it. Rendering an
              empty box would imply authentication that is not there. */}
          {me.data?.authenticated === true && (
            <SidebarFooter>
              <span
                className="truncate px-2 text-sm text-muted-foreground group-data-[collapsible=icon]:hidden"
                title={me.data.name !== '' ? me.data.name : me.data.login}
              >
                {me.data.login}
              </span>
            </SidebarFooter>
          )}
        </Sidebar>
        <SidebarInset>
          <header className="sticky top-0 z-40 flex h-14 shrink-0 items-center gap-2 border-b border-border bg-background/90 px-4 backdrop-blur">
            <SidebarTrigger className="-ml-1" />
            <Separator
              orientation="vertical"
              className="mr-1 data-[orientation=vertical]:h-4"
            />
            <span className="text-sm font-semibold tracking-tight md:hidden">
              tailsite
            </span>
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
 * The two destinations. `isActive` comes from the router rather than the link's
 * own `activeProps`, because the shadcn button needs to know it is active for
 * its styling and its tooltip. `matchRoute` is exact by default, which is what
 * keeps "Sites" from lighting up on `/new` and `/d/$name`.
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
              tooltip="Sites"
              render={<Link to="/" onClick={closeOnNavigate} />}
            >
              <LayoutGridIcon />
              <span>Sites</span>
            </SidebarMenuButton>
          </SidebarMenuItem>
          <SidebarMenuItem>
            <SidebarMenuButton
              isActive={matchRoute({ to: '/new' }) !== false}
              tooltip="New site"
              render={<Link to="/new" onClick={closeOnNavigate} />}
            >
              <PlusIcon />
              <span>New site</span>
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
