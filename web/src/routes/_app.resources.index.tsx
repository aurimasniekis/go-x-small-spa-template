// example:file
import * as React from 'react'
import { Badge, Button, Chip, EmptyState, RelativeTime, tintFor } from '@aurimasniekis/ts-x-ui'
import { ListLayout, Page } from '@aurimasniekis/ts-x-ui/layouts'
import { useCan } from '@aurimasniekis/ts-x-ui/permissions'
import { asOneOf, asText, searchParams } from '@aurimasniekis/ts-x-ui/router'
import { DataTable, type Column } from '@aurimasniekis/ts-x-ui/tables'
import { useQuery } from '@tanstack/react-query'
import { createFileRoute } from '@tanstack/react-router'
import { Boxes, Pencil, Plus, Trash2 } from 'lucide-react'
import { useDeleteResource } from '@/resources/actions'
import { resourceQuery, resourcesQuery, type Resource } from '@/resources/queries'
import { ResourceDialog } from '@/resources/resource-dialog'
import { queryClient } from '@/api'

const sorts = ['name', '-name', 'created_at', '-created_at', 'updated_at', '-updated_at'] as const

export const Route = createFileRoute('/_app/resources/')({
  // Search, filter, order and page are in the address, so a list can be shared.
  validateSearch: searchParams({ q: asText, enabled: asOneOf(['true', 'false']), sort: asOneOf(sorts), cursor: asText }),
  component: Resources,
})

const columns: Column<Resource>[] = [
  { id: 'name', header: 'Name', rowHeader: true, sortable: true, cell: (r) => r.name },
  { id: 'tags', header: 'Tags', from: 'md', cell: (r) => <span className="flex flex-wrap gap-1">{r.tags?.map((t) => <Chip key={t} tone={tintFor(t)}>{t}</Chip>)}</span> },
  { id: 'enabled', header: 'State', cell: (r) => <Badge tone={r.enabled ? 'success' : 'neutral'}>{r.enabled ? 'Enabled' : 'Disabled'}</Badge> },
  { id: 'updated_at', header: 'Changed', sortable: true, from: 'sm', align: 'right', cell: (r) => <RelativeTime value={r.updated_at} /> },
]

function Resources() {
  const search = Route.useSearch()
  const navigate = Route.useNavigate()
  const mayWrite = useCan('resources:write')
  const q = useQuery(resourcesQuery({ ...search, limit: 25 }))
  const [dialog, setDialog] = React.useState<{ resource?: Resource; etag?: string }>()
  const remove = useDeleteResource()
  const sort = search.sort ?? 'name'
  // Another question starts on the first page.
  const ask = (patch: Partial<typeof search>) => void navigate({ search: (old) => ({ ...old, cursor: undefined, ...patch }), replace: true })
  const edit = async (r: Resource) => {
    const { data, etag } = await queryClient.fetchQuery({ ...resourceQuery(r.id), staleTime: 0 })
    setDialog({ resource: data, etag })
  }
  const create = mayWrite && (
    <Button variant="primary" onClick={() => setDialog({})}>
      <Plus aria-hidden="true" /> New resource
    </Button>
  )
  return (
    <ListLayout header={<Page.Header title="Resources" description="The example module: copy it, then remove it." actions={create} />}>
      <DataTable
        label="Resources"
        mode="server"
        columns={columns}
        rows={q.data?.items ?? undefined}
        rowId={(r) => r.id}
        rowLabel={(r) => r.name}
        // Only for rows of another question: the old ones are dimmed, which a
        // refresh after a change must not do.
        busy={q.isPlaceholderData}
        error={q.error}
        onRetry={() => void q.refetch()}
        search={search.q ?? ''}
        onSearchChange={(v) => ask({ q: v || undefined })}
        filters={{ enabled: search.enabled }}
        onFiltersChange={(f) => ask({ enabled: f.enabled as 'true' | 'false' | undefined })}
        sort={{ id: sort.replace('-', ''), desc: sort.startsWith('-') }}
        onSortChange={(s) => ask({ sort: `${s.desc ? '-' : ''}${s.id}` as (typeof sorts)[number] })}
        cursor={{ hasPrevious: !!search.cursor, hasNext: !!q.data?.next_cursor, onPrevious: () => window.history.back(), onNext: () => void navigate({ search: (old) => ({ ...old, cursor: q.data?.next_cursor }) }) }}
        onRowClick={(r) => void navigate({ to: '/resources/$id', params: { id: r.id } })}
        rowActions={(r) => [mayWrite && { label: 'Edit', icon: <Pencil />, onSelect: () => void edit(r) }, mayWrite && { label: 'Delete', icon: <Trash2 />, destructive: true, separated: true, onSelect: () => void remove(r) }]}
        toolbar={
          <>
            <DataTable.Search placeholder="Search resources" />
            <DataTable.Filter
              column="enabled"
              label="State"
              options={[
                { value: 'true', label: 'Enabled' },
                { value: 'false', label: 'Disabled' },
              ]}
            />
          </>
        }
        empty={<EmptyState icon={Boxes} title="No resources yet" description="Resources you create are shown here." action={create} />}
      />
      {dialog && <ResourceDialog {...dialog} onClose={() => setDialog(undefined)} />}
    </ListLayout>
  )
}
