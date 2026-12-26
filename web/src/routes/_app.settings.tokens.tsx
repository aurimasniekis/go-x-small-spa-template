import { TokensPage } from '@aurimasniekis/ts-x-ui/tokens'
import { createFileRoute } from '@tanstack/react-router'

export const Route = createFileRoute('/_app/settings/tokens')({ component: () => <TokensPage /> })
