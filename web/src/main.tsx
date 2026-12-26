import { createApplication } from '@aurimasniekis/ts-x-ui/application'
import { AuthProvider } from '@aurimasniekis/ts-x-ui/auth'
import { routerDefaults } from '@aurimasniekis/ts-x-ui/router'
import { createRouter, RouterProvider } from '@tanstack/react-router'
import { client, queryClient } from './api'
import { Logo } from './logo'
import { routeTree } from './routeTree.gen'
import { theme } from './theme'
import './index.css'

const router = createRouter({ ...routerDefaults, routeTree })

declare module '@tanstack/react-router' {
  interface Register {
    router: typeof router
  }
}

createApplication({
  app: { name: 'Starter', logo: <Logo /> },
  client,
  queryClient,
  theme: { theme, defaultMode: 'system' },
  // The session, permissions and enabled modules, for every page.
  providers: (children) => <AuthProvider>{children}</AuthProvider>,
  render: () => <RouterProvider router={router} />,
}).mount()
