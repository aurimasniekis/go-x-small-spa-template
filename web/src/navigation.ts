import type { Navigation } from '@aurimasniekis/ts-x-ui/navigation'
import { House, Settings } from 'lucide-react'
// example:begin
import { Boxes } from 'lucide-react'
// example:end

/**
 * The pages of the sidebar, the phone's tab bar, the command palette and the
 * "g" shortcuts. Entries whose permission or module (feature) is missing are
 * hidden; the server checks again.
 */
export const navigation: Navigation = [
  { id: 'home', label: 'Home', to: '/', icon: House, shortcut: 'g h' },
  // example:begin
  { id: 'resources', label: 'Resources', to: '/resources', icon: Boxes, shortcut: 'g r', permission: 'resources:read', feature: 'example' },
  // example:end
  { id: 'settings', label: 'Settings', to: '/settings', icon: Settings, shortcut: 'g s' },
]
