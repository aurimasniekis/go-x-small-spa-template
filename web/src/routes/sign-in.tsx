import { LoginPage } from '@aurimasniekis/ts-x-ui/auth'
import { createFileRoute } from '@tanstack/react-router'
import { Logo } from '@/logo'

export const Route = createFileRoute('/sign-in')({
  component: () => <LoginPage appName="Starter" logo={<Logo />} />,
})
