import { GeneralPage } from '@aurimasniekis/ts-x-ui/settings'
import { createFileRoute } from '@tanstack/react-router'

export const Route = createFileRoute('/_app/settings/general')({ component: () => <GeneralPage /> })
