import { expect, goodPage, picture, signIn, test } from './fixtures'

test.use({ serverName: 'pages' })

const settings = ['account', 'security', 'tokens', 'appearance', 'general', 'users', 'roles', 'audit', 'webhooks', 'mcp', 'pulse', 'terraform', 'storage', 'retention', 'jobs', 'health', 'about']

test('the sign-in page', async ({ page }, info) => {
  await page.goto('/')
  await expect(page).toHaveURL(/\/sign-in/)
  await expect(page.getByLabel('Username')).toBeVisible()
  await goodPage(page)
  await picture(page, `${info.project.name}-sign-in`)
})

for (const half of [0, 1])
  test(`every page works, part ${half + 1}`, async ({ page }, info) => {
    await signIn(page)
    for (const path of ['/', '/settings', ...settings.map((s) => `/settings/${s}`)].filter((_, i) => i % 2 === half)) {
      await page.goto(path)
      await expect(page.getByRole('heading').first()).toBeVisible()
      await expect(page.getByText(/could not be|Something went wrong/)).toHaveCount(0)
      await goodPage(page)
      await picture(page, `${info.project.name}${path.replaceAll('/', '-')}`)
    }
  })

test('an unknown page and an unknown API path', async ({ page, request }) => {
  await signIn(page)
  await page.goto('/nowhere')
  await expect(page.getByText('There is no such page')).toBeVisible()
  const r = await request.get('/api/v1/nowhere')
  expect(r.status()).toBe(404)
  expect(r.headers()['content-type']).toContain('application/problem+json')
})
