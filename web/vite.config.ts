import { createSPAConfig } from '@aurimasniekis/ts-x-ui/vite'
import { defineConfig } from 'vite'

// `pnpm dev` passes API calls on to the server: STARTER_API=http://127.0.0.1:8097 pnpm dev
export default defineConfig(
  createSPAConfig({
    outDir: '../internal/webui/dist',
    api: process.env.STARTER_API ?? 'http://127.0.0.1:8097',
    proxy: ['/api', '/mcp', '/terralink'],
    defaultMode: 'system',
  }),
)
