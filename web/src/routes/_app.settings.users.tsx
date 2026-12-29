import { UsersPage } from '@aurimasniekis/ts-x-ui/users'
import { createFileRoute } from '@tanstack/react-router'

export const Route = createFileRoute('/_app/settings/users')({ component: () => <UsersPage auditPath="/settings/audit" /> })
