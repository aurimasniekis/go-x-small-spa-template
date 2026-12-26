import { PulsePage } from '@aurimasniekis/ts-x-ui/pulse'
import { createFileRoute } from '@tanstack/react-router'

export const Route = createFileRoute('/_app/settings/pulse')({ component: () => <PulsePage /> })
