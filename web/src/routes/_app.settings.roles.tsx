import { RolesPage } from '@aurimasniekis/ts-x-ui/users'
import { createFileRoute } from '@tanstack/react-router'

export const Route = createFileRoute('/_app/settings/roles')({ component: () => <RolesPage /> })
