// example:file
import { useAppMutation } from '@aurimasniekis/ts-x-ui/api'
import { useConfirm } from '@aurimasniekis/ts-x-ui/notifications'
import { api } from '@/api'
import type { Resource } from './queries'

/** Asks, then deletes. Resolves to whether it was deleted. */
export function useDeleteResource() {
  const confirm = useConfirm()
  const remove = useAppMutation({ mutationFn: (r: Resource) => api.delete('/resources/{id}', { path: { id: r.id } }), success: (_: unknown, r: Resource) => `${r.name} was deleted.`, invalidate: [['resources']] })
  return async (r: Resource): Promise<boolean> => {
    if (!(await confirm({ title: `Delete ${r.name}?`, description: 'This cannot be undone.', tone: 'danger', confirmLabel: 'Delete' }))) return false
    // The error is shown already: a false answer here is enough, and a rejection would be unhandled at the call sites.
    try {
      await remove.mutateAsync(r)
    } catch {
      return false
    }
    return true
  }
}
