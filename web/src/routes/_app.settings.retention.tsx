import { RetentionPage } from '@aurimasniekis/ts-x-ui/storage'
import { createFileRoute } from '@tanstack/react-router'

export const Route = createFileRoute('/_app/settings/retention')({ component: () => <RetentionPage /> })
