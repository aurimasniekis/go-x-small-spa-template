import { createApplication } from '@aurimasniekis/ts-x-ui/application'
import { AuthProvider } from '@aurimasniekis/ts-x-ui/auth'
import { routerDefaults } from '@aurimasniekis/ts-x-ui/router'
import { createRouter, RouterProvider } from '@tanstack/react-router'
import { client, queryClient } from './api'
import { Logo } from './logo'
import { routeTree } from './routeTree.gen'
import { useLook } from './theme'
import './index.css'

const router = createRouter({ ...routerDefaults, routeTree })

declare module '@tanstack/react-router' {
  interface Register {
    router: typeof router
  }
}

// What happens to an account that loses access. These are fixed for this
// server, and the page must say them also when GET /features fails.
// Change them together with a.features in internal/app/app.go: what is given
// here wins over what the server says.
const accountFacts = { keeps_api_tokens: false, stops_webhooks: true }

createApplication({
  app: { name: 'Starter', logo: <Logo /> },
  client,
  queryClient,
  theme: useLook,
  // The session, permissions and enabled modules, for every page.
  providers: (children) => <AuthProvider features={accountFacts}>{children}</AuthProvider>,
  render: () => <RouterProvider router={router} />,
}).mount()
