// example:file
import { queryOptions } from '@tanstack/react-query'
import type { QueryOf } from '@aurimasniekis/ts-x-ui/api'
import { api, type Schemas } from '@/api'
import type { paths } from '@/api.gen'

export type Resource = Schemas['ExampleResource']
export type ResourceInput = Schemas['ExampleInput']
export type ResourceFilter = QueryOf<paths, '/resources'>

// Keys start with the collection: src/live.ts names it to refresh them all.
export const resourcesQuery = (query: ResourceFilter) => queryOptions({ queryKey: ['resources', 'list', query], queryFn: ({ signal }) => api.get('/resources', { query, signal }), placeholderData: (old) => old })
export const resourceQuery = (id: string) => queryOptions({ queryKey: ['resources', 'one', id], queryFn: ({ signal }) => api.getVersioned('/resources/{id}', { path: { id }, signal }) })
