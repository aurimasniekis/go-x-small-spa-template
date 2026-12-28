// example:file
import { ApiProvider } from '@aurimasniekis/ts-x-ui/api'
import { QueryClientProvider } from '@tanstack/react-query'
import { render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, expect, it, vi } from 'vitest'
import { client, queryClient } from '@/api'
import { ResourceDialog } from './resource-dialog'

afterEach(() => vi.unstubAllGlobals())

it('shows what the server says about a field, and keeps the dialog open', async () => {
  const fetch = vi.fn((_input: unknown, _init?: RequestInit) => Promise.resolve(new Response(JSON.stringify({ status: 422, title: 'Invalid', code: 'invalid', errors: [{ field: 'name', message: 'is taken' }] }), { status: 422, headers: { 'Content-Type': 'application/problem+json' } })))
  vi.stubGlobal('fetch', fetch)
  const onClose = vi.fn()
  render(
    <QueryClientProvider client={queryClient}>
      <ApiProvider client={client}>
        <ResourceDialog onClose={onClose} />
      </ApiProvider>
    </QueryClientProvider>,
  )
  await userEvent.type(screen.getByLabelText(/^Name/), 'Alpha')
  await userEvent.click(screen.getByRole('button', { name: 'Create' }))
  await waitFor(() => expect(screen.getByLabelText(/^Name/)).toHaveAccessibleDescription(/is taken/))
  expect(JSON.parse(String(fetch.mock.calls[0]![1]!.body))).toMatchObject({ name: 'Alpha', enabled: true })
  expect(onClose).not.toHaveBeenCalled()
})

it('saves with the version it was opened with, also after a newer one arrives', async () => {
  const fetch = vi.fn((_input: unknown, _init?: RequestInit) => Promise.resolve(new Response(JSON.stringify({ status: 412, title: 'Precondition Failed', code: 'precondition_failed' }), { status: 412, headers: { 'Content-Type': 'application/problem+json' } })))
  vi.stubGlobal('fetch', fetch)
  const old = { id: '1', name: 'Alpha', description: '', tags: [], enabled: true, etag: '"1"', version: 1, created_at: '2026-01-01T00:00:00Z', updated_at: '2026-01-01T00:00:00Z' }
  const dialog = (name: string, etag: string) => (
    <QueryClientProvider client={queryClient}>
      <ApiProvider client={client}>
        <ResourceDialog resource={{ ...old, name }} etag={etag} onClose={() => {}} />
      </ApiProvider>
    </QueryClientProvider>
  )
  const { rerender } = render(dialog('Alpha', '"1"'))
  rerender(dialog('Theirs', '"2"'))
  await userEvent.click(screen.getByRole('button', { name: 'Save' }))
  await screen.findByText('Someone else changed this resource after you opened it. Copy what you want to keep, then close the dialog and open it again to see their version.')
  expect(screen.getByLabelText(/^Name/)).toHaveValue('Alpha')
  expect(fetch.mock.calls[0]![1]!.headers).toMatchObject({ 'If-Match': '"1"' })
  expect(JSON.parse(String(fetch.mock.calls[0]![1]!.body))).toMatchObject({ name: 'Alpha' })
})
