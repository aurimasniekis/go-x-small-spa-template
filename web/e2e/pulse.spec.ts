import { expect, goodPage, picture, signIn, test } from './fixtures'

// The first answer is a 503.
test.use({ serverName: 'pulse', refusals: /status of 503/ })

// The server has no Pulse here, so the two answers about the event are made
// up. What they rest on is tested with a real one in internal/app.
test('an event that Pulse refuses is given up after a question', async ({ page }) => {
  const refused = { id: 'evt_1', subject: 'evt.starter.user.created', error: 'no response from stream', since: new Date().toISOString() }
  const status = { state: 'connected', url: 'tls://pulse.example.com:4222', pending: 3, published: 5, dead: 0 }
  // While Pulse refuses, the server has the same text in three places.
  const refusing = { ...status, state: 'error', error: refused.error, last_error: refused.error, refused }
  let waits = true
  let connected = false
  await page.route('**/api/v1/pulse/status', (route) => route.fulfill({ json: waits ? refusing : { ...status, pending: 2, dead: 1 } }))
  await page.route('**/api/v1/pulse/events/evt_1/give-up', async (route) => {
    expect(route.request().method()).toBe('POST')
    expect(route.request().headers()['x-csrf-token']).toBeTruthy()
    if (!connected) {
      connected = true
      await route.fulfill({ status: 503, contentType: 'application/problem+json', json: { status: 503, code: 'unavailable', detail: 'Pulse does not refuse this event at the moment, so it still waits.' } })
      return
    }
    waits = false
    await route.fulfill({ json: { ...status, pending: 2, dead: 1 } })
  })

  await signIn(page)
  await page.goto('/settings/pulse')
  const give = page.getByRole('button', { name: 'Give up this event' })
  await expect(page.getByText('2 events wait behind it.')).toBeVisible()
  await expect(page.getByText(refused.error)).toHaveCount(1)
  await goodPage(page)
  await picture(page, 'pulse-refused')
  await give.click()
  const dialog = page.getByRole('alertdialog', { name: 'Give up this event?' })
  await expect(dialog).toContainText(refused.subject)
  const confirm = dialog.getByRole('button', { name: 'Give up event' })

  // A refusal to do it says that the event still waits.
  await confirm.click()
  await expect(page.getByText('so it still waits').first()).toBeVisible()
  await expect(page.getByText('may have been sent')).toHaveCount(0)
  await expect(dialog).toBeVisible()

  await confirm.click()
  await expect(dialog).toBeHidden()
  await expect(give).toHaveCount(0)
  await expect(page.getByText('The event was given up.').first()).toBeAttached()
})
