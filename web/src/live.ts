import type { RealtimeProviderProps } from '@aurimasniekis/ts-x-ui/realtime'

/**
 * Which queries a change makes stale, by the kind of thing that changed. Add a
 * line for every kind the server announces (Kinds of its module).
 */
export const affected: RealtimeProviderProps['affected'] = {
  user: [['users']],
  settings: [['settings'], ['features']],
  webhook: [['webhooks'], ['webhook-deliveries']],
  // example:begin
  resource: [['resources']],
  // example:end
}
