import { settings as registry } from '../src/settings'
import { csrf, expect, goodPage, picture, signIn, test } from './fixtures'

test.use({ serverName: 'pages' })

const settings = registry.pages.map((p) => p.id)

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

test('settings stay in the middle of a wide window', async ({ page }, info) => {
  test.skip(info.project.name === 'phone', 'a phone has no wide window')
  await page.setViewportSize({ width: 2000, height: 1200 })
  await signIn(page)
  await page.goto('/settings/general')
  await expect(page.getByRole('heading', { level: 1, name: 'General' })).toBeVisible()
  const gaps = await page.evaluate(() => {
    const main = document.querySelector('main')!.getBoundingClientRect()
    const nav = document.querySelector('main nav[aria-label="Settings"]')!.getBoundingClientRect()
    const content = document.querySelector('main h1')!.closest('[data-part=content]')!.getBoundingClientRect()
    return { left: nav.left - main.left, right: main.right - content.right }
  })
  expect(gaps.left).toBeGreaterThan(100)
  expect(Math.abs(gaps.left - gaps.right)).toBeLessThanOrEqual(2)
  await picture(page, 'settings-wide')
})

test('code is coloured, and Terraform resources open to their schema', async ({ page }, info) => {
  await signIn(page)
  await page.goto('/settings/mcp')
  await expect(page.locator('pre .text-syntax-property', { hasText: '"mcpServers"' })).toBeVisible()
  await page.goto('/settings/terraform')
  await expect(page.locator('pre .text-syntax-keyword', { hasText: /^provider$/ })).toBeVisible()
  const row = page.getByRole('button', { name: /tl_starter_webhook/ })
  await row.click()
  await expect(page.getByRole('region', { name: 'Required attributes' })).toContainText('url')
  await expect(page.getByText('terraform import tl_starter_webhook.example')).toBeVisible()
  await goodPage(page)
  await page.getByRole('region', { name: 'Required attributes' }).evaluate((e) => e.scrollIntoView())
  await picture(page, `${info.project.name}-terraform-schema`)
})

for (const half of [0, 1])
  test(`the command palette knows the sections of every page, part ${half + 1}`, async ({ page }, info) => {
    test.skip(info.project.name === 'phone', 'the same on a desktop')
    await signIn(page)
    for (const p of registry.pages.filter((_, i) => i % 2 === half)) {
      await page.goto(p.to)
      await expect(page.getByRole('heading', { level: 1 })).toBeVisible()
      await expect.soft(page.locator('main section[id] h2'), `sections of ${p.id} in src/settings.ts`).toHaveText((p.sections ?? []).map((s) => (typeof s === 'string' ? s : s.label)))
    }
  })

test('the command palette finds settings pages and their sections', async ({ page }, info) => {
  test.skip(info.project.name === 'phone', 'the same list as on a desktop')
  await signIn(page)
  await page.getByRole('button', { name: /^Search/ }).click()
  const palette = page.getByRole('dialog', { name: 'Command palette' })
  await palette.getByRole('combobox').fill('mcp act')
  await picture(page, 'palette-settings')
  await palette.getByRole('option', { name: /MCP › Activity/ }).click()
  await expect(page).toHaveURL(/\/settings\/mcp#activity$/)
  await expect(page.getByRole('heading', { name: 'Activity' })).toBeInViewport()
  // The same one again, after scrolling away.
  await page.evaluate(() => window.scrollTo(0, 0))
  await page.getByRole('button', { name: /^Search/ }).click()
  await palette.getByRole('combobox').fill('mcp activity')
  await page.keyboard.press('Enter')
  await expect(page.getByRole('heading', { name: 'Activity' })).toBeInViewport()
  // Another one of the same page.
  await page.getByRole('button', { name: /^Search/ }).click()
  await palette.getByRole('combobox').fill('mcp connect')
  await page.keyboard.press('Enter')
  await expect(page).toHaveURL(/#connect$/)
  await expect(page.getByRole('heading', { name: 'Connect' })).toBeInViewport()
})

test('focus rings in the settings menu are not cut off', async ({ page }, info) => {
  test.skip(info.project.name === 'phone', 'a phone has no menu')
  await signIn(page)
  await page.goto('/settings/webhooks')
  await page.getByRole('navigation', { name: 'Settings' }).getByRole('link', { name: 'Webhooks' }).focus()
  await page.keyboard.press('Tab')
  const link = page.getByRole('navigation', { name: 'Settings' }).getByRole('link', { name: 'MCP' })
  await expect(link).toBeFocused()
  const room = await link.evaluate((e) => {
    const s = getComputedStyle(e)
    let box: Element = e
    while (getComputedStyle(box).overflowY === 'visible') box = box.parentElement!
    return e.getBoundingClientRect().left - box.getBoundingClientRect().left - parseFloat(s.outlineWidth) - parseFloat(s.outlineOffset)
  })
  expect(room).toBeGreaterThanOrEqual(0)
  await picture(page, 'settings-focus')
})

test('the webhooks page shows how many events wait', async ({ page }, info) => {
  await signIn(page)
  const { request } = page.context()
  const headers = await csrf(page)
  const put = async (path: string, data: object) => {
    const etag = (await request.get(path)).headers()['etag']!
    expect((await request.put(path, { data, headers: { ...headers, 'If-Match': etag } })).status()).toBe(200)
  }
  await put('/api/v1/settings/webhooks', { allow_http: true, allowed_networks: ['127.0.0.0/8'] })
  // Nothing answers there, so the event waits for its next attempt, and then for the webhook.
  const hook = { name: 'Reports', url: 'http://127.0.0.1:9', enabled: true, event_types: ['user.created'] }
  const made = await request.post('/api/v1/webhooks', { data: hook, headers })
  expect(made.status()).toBe(201)
  expect((await request.post('/api/v1/users', { data: { username: 'nora', roles: ['viewer'], password: 'a-viewer-password' }, headers })).status()).toBe(201)
  const { id } = (await made.json()) as { id: string }
  await put(`/api/v1/webhooks/${id}`, { ...hook, enabled: false })

  await page.goto('/settings/webhooks')
  const row = page.getByRole('row', { name: /Reports/ })
  await expect(row.getByText('Disabled')).toBeVisible()
  await expect(row.getByRole('cell', { name: '1', exact: true })).toBeVisible()
  await goodPage(page)
  await picture(page, `${info.project.name}-webhook-waiting`)
})
