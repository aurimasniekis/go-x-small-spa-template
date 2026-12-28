// example:file
import { csrf, expect, goodPage, picture, signIn, test } from './fixtures'

// The application's zone is Vilnius and the browser is in New York: what is
// typed and shown is Vilnius time, and the server gets the instant.
test.use({ serverName: 'zone', timezoneId: 'America/New_York' })

test('a time is typed, shown and kept as the same instant in another zone than the browser', async ({ page }) => {
  await signIn(page)
  const api = page.context().request
  const headers = await csrf(page)
  const general = '/api/v1/settings/general'
  const set = await api.put(general, { data: { instance_name: 'Zones', timezone: 'Europe/Vilnius' }, headers: { ...headers, 'If-Match': (await api.get(general)).headers().etag! } })
  expect(set.status(), await set.text()).toBe(200)

  await page.goto('/resources')
  await page.getByRole('button', { name: 'New resource' }).first().click()
  const dialog = page.getByRole('dialog')
  const field = dialog.getByLabel('Review at')
  await dialog.getByLabel('Name').fill('Boiler')
  await field.fill('2030-03-15T09:30')
  await expect(dialog.getByText('Europe/Vilnius')).toBeVisible()
  await goodPage(page)
  await picture(page, 'resource-dialog-zone')
  await dialog.getByRole('button', { name: 'Create' }).click()
  await expect(dialog).toBeHidden()

  const { items } = (await (await api.get('/api/v1/resources')).json()) as { items: { id: string }[] }
  const one = `/api/v1/resources/${items[0]!.id}`
  const stored = async () => ((await (await api.get(one)).json()) as { review_at?: string }).review_at
  expect(await stored()).toBe('2030-03-15T07:30:00Z')

  await page.goto(`/resources/${items[0]!.id}`)
  await expect(page.getByRole('main').getByText(/15 Mar 2030.*09:30/)).toBeVisible()
  await expect(page.getByText('Times in Europe/Vilnius')).toBeVisible()
  await goodPage(page)
  await picture(page, 'resource-zone')

  const save = async () => {
    await dialog.getByRole('button', { name: 'Save' }).click()
    await expect(dialog).toBeHidden()
  }
  const open = async () => {
    await page.getByRole('button', { name: 'Edit' }).click()
    await expect(dialog).toBeVisible()
  }
  // Opened and saved without a change.
  await open()
  await expect(field).toHaveValue('2030-03-15T09:30')
  await save()
  expect(await stored()).toBe('2030-03-15T07:30:00Z')

  // The clocks skip 03:30 on 31 March: it moves to 04:30.
  await open()
  await field.fill('2030-03-31T03:30')
  await field.press('Enter')
  await expect(dialog).toBeHidden()
  expect(await stored()).toBe('2030-03-31T01:30:00Z')
  // They show 03:30 twice on 27 October: a typed one is the first.
  await open()
  await field.fill('2030-10-27T03:30')
  await save()
  expect(await stored()).toBe('2030-10-27T00:30:00Z')
  // A stored second one stays when nothing is typed.
  const again = await api.put(one, { data: { name: 'Boiler', enabled: true, review_at: '2030-10-27T01:30:00Z' }, headers: { ...headers, 'If-Match': (await api.get(one)).headers().etag! } })
  expect(again.status(), await again.text()).toBe(200)
  await page.reload()
  await open()
  await expect(field).toHaveValue('2030-10-27T03:30')
  await save()
  expect(await stored()).toBe('2030-10-27T01:30:00Z')

  // Partly filled is neither sent nor taken as empty: the dialog says so.
  await open()
  await field.focus()
  await field.press('Delete')
  await dialog.getByRole('button', { name: 'Save' }).click()
  await expect(field).toHaveAttribute('aria-invalid', 'true')
  await expect(dialog).toBeVisible()
  expect(await stored()).toBe('2030-10-27T01:30:00Z')
  await dialog.getByRole('button', { name: 'Cancel' }).click()
  await page.getByRole('alertdialog').or(dialog).waitFor({ state: 'hidden' })

  // Emptied is no time.
  await open()
  await dialog.getByRole('button', { name: 'Clear date and time' }).click()
  await save()
  expect(await stored()).toBeUndefined()
  await expect(page.getByRole('main').getByText('Not set')).toBeVisible()
})
