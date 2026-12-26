import { createPreferences, usePreferences } from '@aurimasniekis/ts-x-ui/preferences'
import { presetTheme, presets } from '@aurimasniekis/ts-x-ui/presets'
import { createTheme } from '@aurimasniekis/ts-x-ui/theme'

/**
 * The look of the application. `brand` alone recolours buttons, links, focus
 * and navigation; see docs/customization.md for the rest, or try values in the
 * theme editor of ts-x-ui's playground and paste its result here.
 */
const own = createTheme({
  name: 'starter',
  // brand: '#0ea5e9',
})

/** What somebody chose under Settings, Appearance. It is kept in the browser. */
export const look = createPreferences<{ preset?: string; accent?: string }>({ key: 'starter.look', version: 1, defaults: {} })

/** The theme in use. To offer no choice, pass `own` to createApplication instead and use the plain AppearancePage. */
export function useLook() {
  const preset = usePreferences(look, (s) => s.preset)
  const accent = usePreferences(look, (s) => s.accent)
  return { theme: themeOf(preset, accent), defaultMode: 'system' as const }
}

let last: { key: string; theme: typeof own } | undefined
function themeOf(preset: string | undefined, accent: string | undefined) {
  const key = `${preset ?? ''} ${accent ?? ''}`
  if (last?.key !== key) {
    const base = presets.some((p) => p.id === preset) ? presetTheme(preset!) : own
    last = { key, theme: accent ? createTheme({ name: base.name, extends: base, brand: accent }) : base }
  }
  return last.theme
}
