import { AuditPage } from '@aurimasniekis/ts-x-ui/audit'
import { createFileRoute } from '@tanstack/react-router'

export const Route = createFileRoute('/_app/settings/audit')({ component: () => <AuditPage /> })
