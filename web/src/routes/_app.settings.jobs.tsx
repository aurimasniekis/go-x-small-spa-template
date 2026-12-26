import { JobsPage } from '@aurimasniekis/ts-x-ui/jobs'
import { createFileRoute } from '@tanstack/react-router'

export const Route = createFileRoute('/_app/settings/jobs')({ component: () => <JobsPage /> })
