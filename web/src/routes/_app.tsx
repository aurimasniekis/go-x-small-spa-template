import { AuthGuard, UserMenu } from '@aurimasniekis/ts-x-ui/auth'
import { AppShell, useSidebar } from '@aurimasniekis/ts-x-ui/layouts'
import { RealtimeProvider } from '@aurimasniekis/ts-x-ui/realtime'
import { createFileRoute, Outlet } from '@tanstack/react-router'
import { affected } from '@/live'
import { navigation } from '@/navigation'
import { settings } from '@/settings'

/** The frame around every signed-in page. Without a session it leads to /sign-in. */
export const Route = createFileRoute('/_app')({
  component: () => (
    <AuthGuard>
      <RealtimeProvider affected={affected}>
        <AppShell navigation={navigation} settings={settings} sidebarFooter={<Me />}>
          <Outlet />
        </AppShell>
      </RealtimeProvider>
    </AuthGuard>
  ),
})

function Me() {
  const { collapsed, mode } = useSidebar()
  return <UserMenu compact={collapsed && mode !== 'mobile'} />
}
