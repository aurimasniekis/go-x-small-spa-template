import { createClient, createQueryClient } from '@aurimasniekis/ts-x-ui/api'
import type { components, paths } from './api.gen'

/** The server's API, typed from api/openapi.yaml. `make gen` writes the types. */
export const client = createClient<paths>({ appName: 'Starter' })
export const { api } = client

export const queryClient = createQueryClient()

/** The JSON types of the API by name. */
export type Schemas = components['schemas']
