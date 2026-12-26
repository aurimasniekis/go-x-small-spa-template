// example:file
import { Button, Dialog } from '@aurimasniekis/ts-x-ui'
import { useAppMutation } from '@aurimasniekis/ts-x-ui/api'
import { serverSubmit, useAppForm } from '@aurimasniekis/ts-x-ui/forms'
import { UnsavedChangesGuard } from '@aurimasniekis/ts-x-ui/navigation'
import { useStore } from '@tanstack/react-form'
import { api } from '@/api'
import type { Resource, ResourceInput } from './queries'

/** Creates a resource, or changes the given version of one. */
export function ResourceDialog({ resource, etag, onClose, onSaved }: { resource?: Resource; etag?: string; onClose: () => void; onSaved?: (r: Resource) => void }) {
  const save = useAppMutation({
    mutationFn: (body: ResourceInput) => (resource ? api.put('/resources/{id}', { path: { id: resource.id }, body, ifMatch: etag }) : api.post('/resources', { body })),
    success: (r: Resource) => (resource ? `${r.name} was saved.` : `${r.name} was created.`),
    invalidate: [['resources']],
    silentErrors: true, // the form shows it
  })
  const form = useAppForm({
    defaultValues: { name: resource?.name ?? '', description: resource?.description ?? '', tags: resource?.tags ?? [], enabled: resource?.enabled ?? true },
    ...serverSubmit(async (values: { name: string; description: string; tags: string[]; enabled: boolean }) => {
      const saved = await save.mutateAsync(values)
      onSaved?.(saved)
      onClose()
    }, ['name', 'description', 'tags', 'enabled']),
  })
  const dirty = useStore(form.store, (s) => !s.isDefaultValue && !s.isSubmitting && !s.isSubmitted)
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
            <form.FormErrors />
            <form.AppField name="name">{(f) => <f.TextField label="Name" required maxLength={100} />}</form.AppField>
            <form.AppField name="description">{(f) => <f.TextareaField label="Description" maxLength={2000} />}</form.AppField>
            <form.AppField name="tags">{(f) => <f.TagsField label="Tags" hint="Lower-case letters, digits and dashes" />}</form.AppField>
            <form.AppField name="enabled">{(f) => <f.SwitchField label="Enabled" />}</form.AppField>
          </form.FormRoot>
        </form.AppForm>
      </Dialog.Content>
    </Dialog>
  )
}
