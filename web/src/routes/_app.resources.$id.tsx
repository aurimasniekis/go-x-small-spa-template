// example:file
import * as React from 'react'
import { Badge, Button, Card, Chip, KVList, RelativeTime, Text, TimeZoneNote, Timestamp, tintFor } from '@aurimasniekis/ts-x-ui'
import { QueryBoundary } from '@aurimasniekis/ts-x-ui/api'
import { DetailLayout, Page } from '@aurimasniekis/ts-x-ui/layouts'
import { useCan } from '@aurimasniekis/ts-x-ui/permissions'
import { useQuery } from '@tanstack/react-query'
import { createFileRoute } from '@tanstack/react-router'
import { useDeleteResource } from '@/resources/actions'
import { resourceQuery } from '@/resources/queries'
import { ResourceDialog } from '@/resources/resource-dialog'

export const Route = createFileRoute('/_app/resources/$id')({ component: ResourcePage })

function ResourcePage() {
  const { id } = Route.useParams()
  const navigate = Route.useNavigate()
  const mayWrite = useCan('resources:write')
  const q = useQuery(resourceQuery(id))
  const [editing, setEditing] = React.useState(false)
  const remove = useDeleteResource()
  return (
    <QueryBoundary query={q} title="The resource could not be loaded">
      {({ data: r, etag }) => (
        <DetailLayout
          header={
            <Page.Header
              title={r.name}
              breadcrumbs={[{ label: 'Resources', to: '/resources' }, { label: r.name }]}
              back={{ to: '/resources', label: 'Resources' }}
              actions={
                mayWrite && (
                  <>
                    <Button onClick={() => setEditing(true)}>Edit</Button>
                    <Button variant="danger" onClick={() => void remove(r).then((gone) => void (gone && navigate({ to: '/resources' })))}>
                      Delete
                    </Button>
                  </>
                )
              }
            />
          }
          aside={
            <Card title="Facts">
              <KVList
                items={[
                  { label: 'State', value: <Badge tone={r.enabled ? 'success' : 'neutral'}>{r.enabled ? 'Enabled' : 'Disabled'}</Badge> },
                  { label: 'Review at', value: r.review_at ? <Timestamp value={r.review_at} /> : 'Not set' },
                  { label: 'Created', value: <RelativeTime value={r.created_at} /> },
                  { label: 'Changed', value: <RelativeTime value={r.updated_at} /> },
                  { label: 'Identifier', value: r.id, mono: true },
                ]}
              />
              {/* Says the zone where no tooltip can, as on a phone. */}
              <TimeZoneNote className="mt-3" />
            </Card>
          }
        >
          <Card title="Description">
            <Text tone={r.description ? 'secondary' : 'muted'} className="whitespace-pre-wrap">
              {r.description || 'None.'}
            </Text>
            {!!r.tags?.length && (
              <div className="mt-4 flex flex-wrap gap-1.5">
                {r.tags.map((t) => (
                  <Chip key={t} tone={tintFor(t)}>
                    {t}
                  </Chip>
                ))}
              </div>
            )}
          </Card>
          {editing && <ResourceDialog key={r.id} resource={r} etag={etag} onClose={() => setEditing(false)} />}
        </DetailLayout>
      )}
    </QueryBoundary>
  )
}
