import { BootstrapPage } from '@aurimasniekis/ts-x-ui/auth'
import { createFileRoute } from '@tanstack/react-router'
import { Logo } from '@/logo'

/** Makes the first administrator, with the token the server prints when it starts without one. */
export const Route = createFileRoute('/setup')({
  component: () => <BootstrapPage logo={<Logo />} />,
})
