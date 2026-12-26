import { SettingsLayout } from '@aurimasniekis/ts-x-ui/settings'
import { createFileRoute, Outlet } from '@tanstack/react-router'
import { settings } from '@/settings'

export const Route = createFileRoute('/_app/settings')({
  component: () => (
    <SettingsLayout registry={settings}>
      <Outlet />
    </SettingsLayout>
  ),
})
