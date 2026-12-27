import type { Column } from '@aurimasniekis/ts-x-ui/tables'
import { type Webhook, WebhooksPage } from '@aurimasniekis/ts-x-ui/webhooks'
import { createFileRoute } from '@tanstack/react-router'
import type { Schemas } from '../api'

// A disabled webhook keeps what waited for it, which nothing else would show.
const waiting: Column<Webhook> = {
  id: 'waiting',
  header: 'Waiting',
  width: '5rem',
  cell: (w) => {
    const n = (w as Schemas['PublishWebhook']).waiting
    return <span className={n > 0 ? 'tabular text-primary' : 'text-muted'}>{n > 0 ? n : '–'}</span>
  },
}

export const Route = createFileRoute('/_app/settings/webhooks')({
  component: () => <WebhooksPage header="Starter" columns={(own) => [...own, waiting]} />,
})
