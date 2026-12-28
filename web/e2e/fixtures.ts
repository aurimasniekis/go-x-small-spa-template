import path from 'node:path'
import AxeBuilder from '@axe-core/playwright'
import { test as base, expect, type Page } from '@playwright/test'
import { ADMIN, startServer, type Server } from './server'

export { ADMIN, expect, startServer }

/**
 * test gives every file a server of its own, and fails on any error in the
 * console. That includes what the Content-Security-Policy refuses.
 */
export const test = base.extend<{ noErrors: void; refusals: RegExp }, { server: Server; serverName: string }>({
  // What the browser itself logs for a refused request, such as a wrong
  // password. A test that expects another status says so.
  refusals: [/status of 4\d\d/, { option: true }],
  serverName: ['', { option: true, scope: 'worker' }],
  server: [
    async ({ serverName }, use, info) => {
      const s = await startServer(`${info.project.name}-${serverName || 'default'}-${info.workerIndex}`)
      await use(s)
      await s.stop()
    },
    { scope: 'worker' },
  ],
  baseURL: async ({ server }, use) => use(server.url),
  noErrors: [
    async ({ page, refusals }, use) => {
      const errors: string[] = []
      page.on('pageerror', (e) => errors.push(e.message))
      page.on('console', (m) => m.type() === 'error' && !refusals.test(m.text()) && errors.push(m.text()))
      await use()
      expect(errors, 'errors in the browser').toEqual([])
    },
    { auto: true },
  ],
})

export async function signIn(page: Page, who = ADMIN) {
  await page.goto('/sign-in')
  await page.getByLabel('Username').fill(who.username)
  await page.getByLabel('Password', { exact: true }).fill(who.password)
  await page.getByRole('button', { name: 'Sign in', exact: true }).click()
  await expect(page.getByRole('heading', { level: 1, name: 'Home' })).toBeVisible()
}

/** What a request of the page's session needs besides its cookie. */
export async function csrf(page: Page) {
  const me = (await (await page.context().request.get('/api/v1/auth/me')).json()) as { csrf_token: string }
  return { 'X-CSRF-Token': me.csrf_token, Origin: new URL(page.url()).origin }
}

/** goodPage checks accessibility that nothing scrolls sideways, and that the page ends where its content does. */
export async function goodPage(page: Page) {
  await expect(page.locator('[aria-busy="true"]')).toHaveCount(0)
  // Colours in the middle of a transition are not the page's colours.
  await page.evaluate(() => Promise.allSettled(document.getAnimations().filter((a) => a.effect?.getTiming().iterations !== Infinity).map((a) => a.finished)))
  const { violations } = await new AxeBuilder({ page }).withTags(['wcag2a', 'wcag2aa', 'wcag21a', 'wcag21aa', 'wcag22aa']).analyze()
  expect.soft(violations.map((v) => `${v.id}: ${v.nodes.map((n) => `${n.target.join(' ')} ${n.html.slice(0, 160)} ${n.failureSummary}`).join('\n  ')}`), page.url()).toEqual([])
  const over = await page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth)
  expect.soft(over, `sideways overflow of ${page.url()}`).toBeLessThanOrEqual(0)
  const below = await page.evaluate(() => {
    const shell = document.querySelector('[data-shell]')
    return shell ? document.documentElement.scrollHeight - (shell.getBoundingClientRect().bottom + window.scrollY) : 0
  })
  expect.soft(below, `empty space below ${page.url()}`).toBeLessThanOrEqual(2)
}

export const picture = (page: Page, name: string) => page.screenshot({ path: path.join('test-results', 'pictures', `${name}.png`) })
