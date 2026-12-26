import * as React from 'react'
import { createRootRoute, Outlet } from '@tanstack/react-router'

// Part of development builds only.
const Devtools = import.meta.env.DEV ? React.lazy(() => import('@aurimasniekis/ts-x-ui/devtools')) : () => null

export const Route = createRootRoute({
  component: () => (
    <>
      <Outlet />
      <React.Suspense>
        <Devtools />
      </React.Suspense>
    </>
  ),
})
