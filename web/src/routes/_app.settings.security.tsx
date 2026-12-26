import { SecurityPage } from '@aurimasniekis/ts-x-ui/auth'
import { createFileRoute } from '@tanstack/react-router'

export const Route = createFileRoute('/_app/settings/security')({ component: () => <SecurityPage /> })
