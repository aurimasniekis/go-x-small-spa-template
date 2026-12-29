import type { Server } from './server'
import { ADMIN, csrf, expect, goodPage, picture, signIn, startServer, test as base } from './fixtures'

// Each test makes what it needs, so they run side by side.
const test = base
test.describe.configure({ mode: 'parallel' })
test.use({ serverName: 'flow' })

test('signing in takes the right password and leads back to the page asked for', async ({ page }) => {
  await page.goto('/settings/appearance')
  await expect(page).toHaveURL(/\/sign-in/)
  await page.getByLabel('Username').fill(ADMIN.username)
  await page.getByLabel('Password', { exact: true }).fill('wrong')
  await page.getByRole('button', { name: 'Sign in', exact: true }).click()
  await expect(page.getByRole('alert')).toBeVisible()
  await page.getByLabel('Password', { exact: true }).fill(ADMIN.password)
  await page.getByRole('button', { name: 'Sign in', exact: true }).click()
  await expect(page).toHaveURL(/\/settings\/appearance/)
})

test('the theme is kept, and applies before the page is drawn', async ({ page }) => {
  await signIn(page)
  await page.goto('/settings/appearance')
  await page.getByRole('radio', { name: 'Dark', exact: true }).click()
  await expect(page.locator('html')).toHaveAttribute('data-theme', 'dark')
  await page.reload()
  await expect(page.locator('html')).toHaveAttribute('data-theme', 'dark')
  await goodPage(page)
  await picture(page, 'dark-appearance')
  await page.goto('/')
  await goodPage(page)
  await picture(page, 'dark-home')

  await page.goto('/settings/appearance')
  await page.getByRole('radio', { name: 'Solarized Light' }).check({ force: true })
  await page.getByRole('radio', { name: 'Teal' }).check({ force: true })
  await page.reload()
  await expect(page.getByRole('radio', { name: 'Solarized Light' })).toBeChecked()
  await expect(page.locator('html')).toHaveAttribute('data-theme', 'light')
  expect(await page.evaluate(() => getComputedStyle(document.documentElement).getPropertyValue('--bg-canvas').trim().toLowerCase())).toBe('#fdf6e3')
  await goodPage(page)
  await picture(page, 'preset-appearance')
})

// example:begin
test('a resource is created, found, changed in one window and seen in another, and deleted', async ({ page, context }) => {
  await signIn(page)
  await page.goto('/resources')
  await expect(page.getByRole('heading', { level: 1, name: 'Resources' })).toBeVisible()
  for (const name of ['Alpha', 'Beta']) {
    await page.getByRole('button', { name: 'New resource' }).first().click()
    const dialog = page.getByRole('dialog')
    await dialog.getByLabel('Name').fill(name)
    await dialog.getByLabel('Description').fill(`About ${name}`)
    await dialog.getByLabel('Tags').fill('home')
    await dialog.getByLabel('Tags').press('Enter')
    if (name === 'Alpha') {
      await goodPage(page)
      await picture(page, 'resource-dialog')
    }
    await dialog.getByRole('button', { name: 'Create' }).click()
    await expect(dialog).toBeHidden()
  }
  await expect(page.getByRole('row', { name: /Alpha|Beta/ })).toHaveCount(2)

  // A change made elsewhere makes the list ask again. The rows shown stay
  // readable for as long as the answer takes.
  const list = /\/api\/v1\/resources\?/
  let answer!: () => void
  const held = new Promise<void>((resolve) => (answer = resolve))
  await page.route(list, async (route) => {
    await held
    await route.continue()
  })
  const asked = page.waitForRequest(list)
  const api = page.context().request
  const { items } = (await (await api.get('/api/v1/resources')).json()) as { items: { id: string; name: string }[] }
  const beta = `/api/v1/resources/${items.find((r) => r.name === 'Beta')!.id}`
  const changed = await api.put(beta, { data: { name: 'Beta', description: 'About Beta', tags: ['home'], enabled: true }, headers: { ...(await csrf(page)), 'If-Match': (await api.get(beta)).headers().etag! } })
  expect(changed.status(), await changed.text()).toBe(200)
  await asked
  await goodPage(page)
  answer()
  await picture(page, 'resources')

  await page.getByPlaceholder('Search resources').fill('bet')
  await expect(page).toHaveURL(/q=bet/)
  await expect(page.getByRole('row')).toHaveCount(2)
  await page.reload()
  await expect(page.getByRole('row')).toHaveCount(2)
  await page.getByPlaceholder('Search resources').fill('')
  await expect(page.getByRole('row', { name: /Alpha|Beta/ })).toHaveCount(2)

  // The other window learns of the change by itself.
  const other = await context.newPage()
  await other.goto('/resources')
  await other.getByText('Alpha', { exact: true }).click()
  await expect(other.getByRole('heading', { level: 1, name: 'Alpha' })).toBeVisible()
  await goodPage(other)
  await picture(other, 'resource')
  await page.getByRole('row', { name: /Alpha/ }).getByRole('button', { name: /Actions|More/ }).click()
  await page.getByRole('menuitem', { name: 'Edit' }).click()
  await page.getByRole('dialog').getByLabel('Name').fill('Gamma')
  await page.getByRole('dialog').getByRole('button', { name: 'Save' }).click()
  await expect(other.getByRole('heading', { level: 1, name: 'Gamma' })).toBeVisible()

  // Leaving unsaved changes asks first.
  await other.getByRole('button', { name: 'Edit' }).click()
  await other.getByRole('dialog').getByLabel('Name').fill('Delta')
  await other.goBack()
  await other.getByRole('button', { name: 'Stay' }).click()
  await expect(other.getByRole('dialog').getByLabel('Name')).toHaveValue('Delta')
  await other.getByRole('dialog').getByRole('button', { name: 'Cancel' }).click()

  await other.getByRole('button', { name: 'Delete' }).click()
  await other.getByRole('alertdialog').getByRole('button', { name: 'Delete' }).click()
  await expect(other).toHaveURL(/\/resources$/)
  await expect(page.getByRole('row', { name: /Gamma/ })).toHaveCount(0)
})

test('a change based on an old version is refused, and the form keeps what was typed', async ({ page, request }) => {
  await signIn(page)
  const made = await page.context().request.post('/api/v1/resources', { data: { name: 'Shared', description: '', tags: [], enabled: true }, headers: await csrf(page) })
  expect(made.status(), await made.text()).toBe(201)
  await page.goto('/resources')
  await page.getByText('Shared', { exact: true }).click()
  await page.getByRole('button', { name: 'Edit' }).click()
  const dialog = page.getByRole('dialog')
  await dialog.getByLabel('Name').fill('Mine')
  const id = page.url().split('/').pop()!
  const api = page.context().request
  const got = await api.get(`/api/v1/resources/${id}`)
  const saved = await api.put(`/api/v1/resources/${id}`, { data: { name: 'Theirs', description: '', tags: [], enabled: true }, headers: { ...(await csrf(page)), 'If-Match': got.headers().etag! } })
  expect(saved.status(), await saved.text()).toBe(200)
  await dialog.getByRole('button', { name: 'Save' }).click()
  await expect(dialog.getByRole('alert')).toBeVisible()
  await expect(dialog.getByLabel('Name')).toHaveValue('Mine')
  expect((await request.get('/api/v1/resources')).status()).toBe(401)
})

// The live update is waited for, so that it always arrives between opening and saving.
for (const from of ['page', 'list'] as const) {
  test(`a form opened from the ${from} saves with the version it was opened with`, async ({ page }) => {
    await signIn(page)
    const api = page.context().request
    const name = `Held on the ${from}`
    const made = await api.post('/api/v1/resources', { data: { name, description: '', tags: [], enabled: true }, headers: await csrf(page) })
    expect(made.status(), await made.text()).toBe(201)
    const one = `/api/v1/resources/${((await made.json()) as { id: string }).id}`

    // The stream must be connected before the other change, or the update is not seen.
    const live = page.waitForResponse(/\/api\/v1\/changes/)
    await page.goto('/resources')
    await live
    if (from === 'page') {
      await page.getByText(name, { exact: true }).click()
      await page.getByRole('button', { name: 'Edit' }).click()
    } else {
      await page.getByRole('row', { name }).getByRole('button', { name: /Actions|More/ }).click()
      await page.getByRole('menuitem', { name: 'Edit' }).click()
    }
    const dialog = page.getByRole('dialog')
    await dialog.getByLabel('Name').fill('Mine')

    const theirs = `Theirs, ${name}`
    const saved = await api.put(one, { data: { name: theirs, description: '', tags: [], enabled: true }, headers: { ...(await csrf(page)), 'If-Match': (await api.get(one)).headers().etag! } })
    expect(saved.status(), await saved.text()).toBe(200)
    // Behind the dialog, so not found by role.
    await expect(page.locator(from === 'page' ? 'h1' : 'table').getByText(theirs)).toBeVisible()

    await dialog.getByRole('button', { name: 'Save' }).click()
    await expect(dialog.getByRole('alert')).toContainText('Someone else changed this resource after you opened it. Copy what you want to keep, then close the dialog and open it again to see their version.')
    await expect(dialog.getByLabel('Name')).toHaveValue('Mine')
    expect(await (await api.get(one)).json()).toMatchObject({ name: theirs })
  })
}

test('a session that ended during a save leaves no error after signing in again', async ({ page }) => {
  await signIn(page)
  const api = page.context().request
  const headers = await csrf(page)
  const made = await api.post('/api/v1/resources', { data: { name: 'Lamp', enabled: true }, headers })
  expect(made.status()).toBe(201)
  const { id } = (await made.json()) as { id: string }
  await page.goto(`/resources/${id}`)
  await page.getByRole('button', { name: 'Edit' }).click()
  const dialog = page.getByRole('dialog', { name: 'Edit Lamp' })
  await dialog.getByLabel('Name').fill('Desk lamp')
  // The session ends between the click and the request.
  await page.route(`**/api/v1/resources/${id}`, async (route) => {
    if (route.request().method() === 'PUT') expect((await api.post('/api/v1/auth/logout', { headers })).ok()).toBe(true)
    await route.continue()
  })
  await dialog.getByRole('button', { name: 'Save' }).click()
  const ended = page.getByRole('dialog', { name: 'Your session has ended' })
  await ended.getByLabel('Username').fill(ADMIN.username)
  await ended.getByLabel('Password', { exact: true }).fill(ADMIN.password)
  await page.unroute(`**/api/v1/resources/${id}`)
  await ended.getByRole('button', { name: 'Sign in', exact: true }).click()
  await expect(ended).toBeHidden()
  await expect(page.getByText('may not have been carried out')).toBeVisible()
  await expect(dialog.getByRole('alert')).toHaveCount(0)
  await expect(dialog.getByLabel('Name')).toHaveValue('Desk lamp')
  await dialog.getByRole('button', { name: 'Save' }).click()
  await expect(page.getByRole('heading', { level: 1, name: 'Desk lamp' })).toBeVisible()
})
// example:end

test('storage is cleaned up after a preview', async ({ page }) => {
  await signIn(page)
  await page.goto('/settings/storage')
  await page.getByRole('button', { name: 'Clean up Audit log' }).click()
  const dialog = page.getByRole('dialog')
  await expect(dialog).toBeVisible()
  await dialog.getByRole('button', { name: 'Check what would go' }).click()
  await expect(dialog.getByText(/Nothing/).first()).toBeVisible()
  await goodPage(page)
  await picture(page, 'cleanup')
})

test('an API token is shown once and works', async ({ page, playwright, server }) => {
  await signIn(page)
  await page.goto('/settings/tokens')
  await page.getByRole('button', { name: 'New token' }).first().click()
  const dialog = page.getByRole('dialog')
  await dialog.getByLabel('Name').fill('script')
  await goodPage(page)
  await picture(page, 'token-dialog')
  await dialog.getByRole('button', { name: /^Create/ }).click()
  await expect(page.getByRole('dialog', { name: 'Copy your token now' })).toBeVisible()
  const token = await page.getByRole('dialog').locator('code').first().innerText()
  const script = await playwright.request.newContext({ baseURL: server.url, extraHTTPHeaders: { Authorization: `Bearer ${token}` } })
  expect((await script.get('/api/v1/settings/general')).status()).toBe(200)
  await script.dispose()
})

test('a viewer sees only what a viewer may', async ({ page, browser, server }) => {
  await signIn(page)
  await page.goto('/settings/users')
  await page.getByRole('button', { name: 'New user' }).click()
  const dialog = page.getByRole('dialog')
  await dialog.getByLabel('Username').fill('vera')
  await dialog.getByLabel('Password', { exact: true }).fill('a-viewer-password')
  await dialog.getByRole('radio', { name: /Viewer/ }).click()
  await goodPage(page)
  await picture(page, 'user-dialog')
  await dialog.getByRole('button', { name: /^(Create|Add)/ }).click()
  await expect(page.getByRole('row', { name: /vera/ })).toBeVisible()

  const context = await browser.newContext({ baseURL: server.url })
  const vera = await context.newPage()
  await signIn(vera, { username: 'vera', password: 'a-viewer-password' })
  await vera.goto('/settings/account')
  await expect(vera.getByRole('link', { name: 'API tokens' })).toBeVisible()
  await expect(vera.getByRole('link', { name: 'Users' })).toHaveCount(0)
  await vera.goto('/settings/users')
  await expect(vera.getByRole('button', { name: 'New user' })).toHaveCount(0)
  await picture(vera, 'viewer-users')
  expect((await context.request.get('/api/v1/users')).status()).toBe(403)
  await context.close()
})

test('before an account loses its access, the page says what ends', async ({ page, browser }) => {
  await signIn(page)
  const { request } = page.context()
  const headers = await csrf(page)
  const made = await request.post('/api/v1/users', { data: { username: 'tom', roles: ['admin'], password: 'a-second-password' }, headers })
  expect(made.status(), await made.text()).toBe(201)

  // tom adds a webhook. It is for an event that does not happen here.
  const path = '/api/v1/settings/webhooks'
  const etag = (await request.get(path)).headers()['etag']!
  expect((await request.put(path, { data: { allow_http: true, allowed_networks: ['127.0.0.0/8'] }, headers: { ...headers, 'If-Match': etag } })).status()).toBe(200)
  const context = await browser.newContext({ baseURL: new URL(page.url()).origin })
  const tom = await context.newPage()
  await signIn(tom, { username: 'tom', password: 'a-second-password' })
  const hook = { name: 'Billing', url: 'http://127.0.0.1:9', enabled: true, event_types: ['user.deleted'] }
  const added = await context.request.post('/api/v1/webhooks', { data: hook, headers: await csrf(tom) })
  expect(added.status(), await added.text()).toBe(201)
  await context.close()

  // Shown as having a second factor, so that the page offers to turn it off.
  await page.route(/\/api\/v1\/users$/, async (route) => {
    const list = (await (await route.fetch()).json()) as { items: { username: string; two_factor_enabled: boolean }[] }
    for (const u of list.items) if (u.username === 'tom') u.two_factor_enabled = true
    await route.fulfill({ json: list })
  })
  await page.goto('/settings/users')
  const row = page.getByRole('row', { name: /tom/ })
  const actions = row.getByRole('button', { name: /Actions|More/ })

  await row.getByRole('button', { name: 'tom', exact: true }).click()
  const edit = page.getByRole('dialog')
  await expect(edit.getByText('A new password signs the user out everywhere and revokes their API tokens for good.')).toBeVisible()
  await expect(edit.getByText('Turning this off revokes their API tokens for good and turns off the webhooks they added. Enabling the account brings back neither.')).toBeVisible()
  await goodPage(page)
  await picture(page, 'user-change')
  await edit.getByRole('button', { name: 'Cancel' }).click()

  const question = page.getByRole('alertdialog')
  await actions.click()
  await page.getByRole('menuitem', { name: 'Turn off two-factor' }).click()
  await expect(question).toContainText('the password alone signs in afterwards. They are signed out and their API tokens are revoked for good.')
  await goodPage(page)
  await picture(page, 'two-factor-reset')
  await page.keyboard.press('Escape')
  await expect(question).toBeHidden()

  await actions.click()
  await page.getByRole('menuitem', { name: 'Delete' }).click()
  await expect(question).toContainText('Their sessions and API tokens go with the account, and the webhooks they added are turned off.')
  await goodPage(page)
  await picture(page, 'user-delete')
  await question.getByRole('button', { name: 'Cancel' }).click()
  await expect(question).toBeHidden()

  await actions.click()
  await page.getByRole('menuitem', { name: 'Disable' }).click()
  await expect(question).toContainText('They are signed out, their API tokens are revoked for good and the webhooks they added are turned off. Enabling the account again brings back neither.')
  await goodPage(page)
  await picture(page, 'user-disable')
  await question.getByRole('button', { name: 'Disable' }).click()
  await expect(question).toBeHidden()
  await expect(row.getByText('Disabled')).toBeVisible()

  await page.goto('/settings/webhooks')
  const webhook = page.getByRole('row', { name: /Billing/ })
  await expect(webhook.getByText('Added by tom')).toBeVisible()
  await expect(webhook.getByText('Off: the account that added it was disabled')).toBeVisible()
  await goodPage(page)
  await picture(page, 'webhook-account-disabled')
})

test.describe('when the server does not say which features it has', () => {
  test.use({ refusals: /status of (4\d\d|503)/ })

  test('the page still says what an account loses', async ({ page }) => {
    let asked = 0
    await page.route('**/api/v1/features', (route) => {
      asked++
      return route.fulfill({ status: 503, contentType: 'application/problem+json', json: { status: 503, title: 'Service Unavailable' } })
    })
    await signIn(page)
    const { request } = page.context()
    const made = await request.post('/api/v1/users', { data: { username: 'uma', roles: ['admin'], password: 'a-third-password' }, headers: await csrf(page) })
    expect(made.status(), await made.text()).toBe(201)

    // Shown as having a second factor, so that the page offers to turn it off.
    await page.route(/\/api\/v1\/users$/, async (route) => {
      const list = (await (await route.fetch()).json()) as { items: { username: string; two_factor_enabled: boolean }[] }
      for (const u of list.items) if (u.username === 'uma') u.two_factor_enabled = true
      await route.fulfill({ json: list })
    })
    await page.goto('/settings/users')
    const row = page.getByRole('row', { name: /uma/ })
    const actions = row.getByRole('button', { name: /Actions|More/ })

    // The page waits until it has given up asking.
    await row.getByRole('button', { name: 'uma', exact: true }).click({ timeout: 15_000 })
    const edit = page.getByRole('dialog')
    await expect(edit.getByText('A new password signs the user out everywhere and revokes their API tokens for good.')).toBeVisible()
    await expect(edit.getByText('Turning this off revokes their API tokens for good and turns off the webhooks they added. Enabling the account brings back neither.')).toBeVisible()
    await edit.getByRole('button', { name: 'Cancel' }).click()

    const question = page.getByRole('alertdialog')
    for (const [action, says] of [
      ['Turn off two-factor', 'They are signed out and their API tokens are revoked for good.'],
      ['Delete', 'Their sessions and API tokens go with the account, and the webhooks they added are turned off.'],
      ['Disable', 'They are signed out, their API tokens are revoked for good and the webhooks they added are turned off. Enabling the account again brings back neither.'],
    ] as const) {
      await actions.click()
      await page.getByRole('menuitem', { name: action }).click()
      await expect(question).toContainText(says)
      await page.keyboard.press('Escape')
      await expect(question).toBeHidden()
    }
    expect(asked, 'GET /features was asked and refused').toBeGreaterThan(0)
  })
})

test.describe('a sign-out the server could not do', () => {
  test.use({ refusals: /status of (4\d\d|500)/ })

  test('is shown as an error, and the user stays signed in', async ({ page }) => {
    await signIn(page)
    await page.route('**/api/v1/auth/logout', (route) =>
      route.fulfill({ status: 500, contentType: 'application/problem+json', body: JSON.stringify({ status: 500, code: 'internal', detail: 'something went wrong' }) }),
    )
    await page.getByRole('button', { name: /admin/ }).last().click()
    await page.getByRole('menuitem', { name: 'Sign out' }).click()
    await expect(page.getByText('you may still be signed in')).toBeVisible()
    await expect(page).not.toHaveURL(/\/sign-in/)
    await expect(page.getByRole('heading', { level: 1, name: 'Home' })).toBeVisible()
  })
})

test('what happened is in the audit log, and signing out ends the session', async ({ page }) => {
  await signIn(page)
  await page.goto('/settings/audit')
  await expect(page.getByRole('row', { name: /user\.create/ }).first()).toBeVisible()
  await picture(page, 'audit')
  await page.getByRole('button', { name: /admin/ }).last().click()
  await page.getByRole('menuitem', { name: 'Sign out' }).click()
  await expect(page).toHaveURL(/\/sign-in/)
  expect((await page.context().request.get('/api/v1/settings/general')).status()).toBe(401)
})

base('the first administrator is made with the token from the log, and settings survive a restart', async ({ page }, info) => {
  const name = `setup-${info.workerIndex}`
  let s: Server = await startServer(name, { admin: false })
  try {
    // A token can start with a hyphen (base64url). \W+ would read that hyphen as
    // the separator and cut the token's first character, so the separator excludes it.
    const token = /setup_token[^\w-]+([A-Za-z0-9_-]{43})(?![A-Za-z0-9_-])/.exec(s.log())?.[1]
    expect(token, s.log()).toHaveLength(43)
    await page.goto(`${s.url}/setup`)
    await page.getByLabel(/token/i).fill(token!)
    await page.getByLabel('Username').fill('owner')
    await page.getByRole('textbox', { name: 'Password', exact: true }).fill('the-owner-password')
    await page.getByLabel('Repeat the password').fill('the-owner-password')
    await goodPage(page)
    await picture(page, 'setup')
    await page.getByRole('button', { name: /Create/ }).click()
    await expect(page.getByRole('heading', { name: /Home|Sign in/ })).toBeVisible()
    if (page.url().includes('sign-in')) {
      await page.getByLabel('Username').fill('owner')
      await page.getByLabel('Password', { exact: true }).fill('the-owner-password')
      await page.getByRole('button', { name: 'Sign in', exact: true }).click()
    }
    await expect(page.getByRole('heading', { level: 1, name: 'Home' })).toBeVisible()
    await page.goto(`${s.url}/settings/retention`)
    await page.getByRole('main').getByRole('textbox').first().fill('400')
    await page.getByRole('button', { name: 'Save' }).click()
    await expect(page.getByRole('button', { name: 'Save' })).toBeHidden()
    await page.goto('about:blank') // its open stream would complain
    await s.stop()
    s = await startServer(name, { admin: false, keep: true })
    await page.goto(`${s.url}/settings/retention`)
    await expect(page.getByRole('main').getByRole('textbox').first()).toHaveValue('400')
  } finally {
    await page.goto('about:blank') // its open stream would complain
    await s.stop()
  }
})
