import { McpPage } from '@aurimasniekis/ts-x-ui/mcp'
import { createFileRoute } from '@tanstack/react-router'

export const Route = createFileRoute('/_app/settings/mcp')({ component: () => <McpPage tokensPath="/settings/tokens" /> })
