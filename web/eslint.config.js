import { config } from '@aurimasniekis/ts-x-ui/eslint'

export default config({ ignores: ['src/api.gen.ts', 'src/routeTree.gen.ts', 'test-results', 'playwright-report', '.e2e'], nodeFiles: ['*.config.{js,ts}', 'e2e/**', 'scripts/**'] })
