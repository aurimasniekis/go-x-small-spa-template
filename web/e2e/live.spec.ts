import { expect, signIn, test } from './fixtures'

// The change stream opens after the page asked for its data. It asks for the
// changes in between with `within`, so nothing is fetched a second time. The
// server is its own: a change of a moment ago is fetched again, as it should.
// The server records its first administrator as a `user` change seconds before,
// and the stream replays it. So the test holds only while the first page shows
// no accounts. An application whose first page lists users has to open another
// page here.
test.use({ serverName: 'live' })
test('a page load asks for recent changes and fetches nothing twice', async ({ page }) => {
  await signIn(page)
  await page.goto('about:blank')

  const asked: string[] = []
  page.on('request', (r) => {
    const { pathname, search } = new URL(r.url())
    if (pathname.startsWith('/api/')) asked.push(pathname + search)
  })
  const stream = page.waitForResponse((r) => r.url().includes('/api/v1/changes?'))
  await page.goto('/')
  expect((await stream).url()).toMatch(/[?&]within=\d+/)
  // A second fetch would follow the first event of the stream at once.
  await page.waitForTimeout(1500)
  expect(asked.filter((u, i) => asked.indexOf(u) !== i), 'asked twice').toEqual([])
})
