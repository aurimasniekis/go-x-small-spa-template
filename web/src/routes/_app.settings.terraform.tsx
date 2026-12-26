import { TerraLinkPage } from '@aurimasniekis/ts-x-ui/terralink'
import { createFileRoute } from '@tanstack/react-router'

export const Route = createFileRoute('/_app/settings/terraform')({ component: () => <TerraLinkPage tokensPath="/settings/tokens" /> })
