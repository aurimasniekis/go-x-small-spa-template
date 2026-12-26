import { WebhooksPage } from '@aurimasniekis/ts-x-ui/webhooks'
import { createFileRoute } from '@tanstack/react-router'

export const Route = createFileRoute('/_app/settings/webhooks')({ component: () => <WebhooksPage header="Starter" /> })
