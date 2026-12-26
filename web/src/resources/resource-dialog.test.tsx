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
