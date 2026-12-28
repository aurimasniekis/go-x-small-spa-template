// example:file
import * as React from 'react'
import { Button, Dialog, Notice } from '@aurimasniekis/ts-x-ui'
import { ApiError, useAppMutation } from '@aurimasniekis/ts-x-ui/api'
import { serverSubmit, useAppForm } from '@aurimasniekis/ts-x-ui/forms'
import { UnsavedChangesGuard } from '@aurimasniekis/ts-x-ui/navigation'
import { useStore } from '@tanstack/react-form'
import { useQueryClient } from '@tanstack/react-query'
import { api } from '@/api'
import type { Resource, ResourceInput } from './queries'

const isConflict = (e: unknown) => e instanceof ApiError && e.status === 412

/** Creates a resource, or changes the given version of one. */
export function ResourceDialog({ onClose, onSaved, ...given }: { resource?: Resource; etag?: string; onClose: () => void; onSaved?: (r: Resource) => void }) {
  // As they were when the dialog opened. A live update behind it must not move
  // the version on: saving would overwrite a change that nobody here has seen.
  const [{ resource, etag }] = React.useState(given)
  const queryClient = useQueryClient()
  const save = useAppMutation({
    mutationFn: (body: ResourceInput) => (resource ? api.put('/resources/{id}', { path: { id: resource.id }, body, ifMatch: etag }) : api.post('/resources', { body })),
    success: (r: Resource) => (resource ? `${r.name} was saved.` : `${r.name} was created.`),
    invalidate: [['resources']],
    silentErrors: true, // the form shows it
    // So that opening it again starts from their version, also without a live update.
    onError: (e) => void (isConflict(e) && queryClient.invalidateQueries({ queryKey: ['resources'] })),
  })
  const form = useAppForm({
    defaultValues: { name: resource?.name ?? '', description: resource?.description ?? '', tags: resource?.tags ?? [], enabled: resource?.enabled ?? true, review_at: resource?.review_at },
    ...serverSubmit(async (values: { name: string; description: string; tags: string[]; enabled: boolean; review_at?: string }) => {
      // An emptied field is no time, which the server takes as one left out.
      const saved = await save.mutateAsync({ ...values, review_at: values.review_at || undefined })
      onSaved?.(saved)
      onClose()
    }, ['name', 'description', 'tags', 'enabled', 'review_at']),
  })
  const dirty = useStore(form.store, (s) => !s.isDefaultValue && !s.isSubmitting && !s.isSubmitted)
  const conflict = isConflict(save.error)
  return (
    <Dialog open onOpenChange={(open) => !open && onClose()}>
      <Dialog.Content
        title={resource ? `Edit ${resource.name}` : 'New resource'}
        footer={
          <form.AppForm>
            <Button variant="ghost" onClick={onClose}>
              Cancel
            </Button>
            <form.SubmitButton form="resource-form">{resource ? 'Save' : 'Create'}</form.SubmitButton>
          </form.AppForm>
        }
      >
        <UnsavedChangesGuard when={dirty} />
        <form.AppForm>
          <form.FormRoot id="resource-form">
            {conflict ? <Notice tone="danger">Someone else changed this resource after you opened it. Copy what you want to keep, then close the dialog and open it again to see their version.</Notice> : <form.FormErrors />}
            <form.AppField name="name">{(f) => <f.TextField label="Name" required maxLength={100} />}</form.AppField>
            <form.AppField name="description">{(f) => <f.TextareaField label="Description" maxLength={2000} />}</form.AppField>
            <form.AppField name="tags">{(f) => <f.TagsField label="Tags" hint="Lower-case letters, digits and dashes" />}</form.AppField>
            <form.AppField name="review_at">{(f) => <f.DateTimeField label="Review at" hint="When to look at it again" clearable />}</form.AppField>
            <form.AppField name="enabled">{(f) => <f.SwitchField label="Enabled" />}</form.AppField>
          </form.FormRoot>
        </form.AppForm>
      </Dialog.Content>
    </Dialog>
  )
}
