import { existsSync, globSync, readFileSync } from 'node:fs'
import type { NavItem } from '@aurimasniekis/ts-x-ui/navigation'
import { describe, expect, it } from 'vitest'
import { navigation } from './navigation'
import { settings } from './settings'

// Links and requirements are plain text, so a typing mistake would go unnoticed.
const server = globSync('../internal/**/*.go').map((f) => readFileSync(f, 'utf8')).join('\n')
const permissions = new Set([...server.matchAll(/Permission\{Object: "(\w+)", Action: "(\w+)"\}/g)].map((m) => `${m[1]}:${m[2]}`))
const route = (to: string) => {
  const name = to === '/' ? '.index' : to.replaceAll('/', '.')
  return existsSync(`src/routes/_app${name}.tsx`) || existsSync(`src/routes/_app${name}.index.tsx`)
}

describe('navigation and settings', () => {
  const entries = [...navigation.flatMap((n): readonly NavItem[] => ('to' in n ? [n, ...(n.items ?? [])] : n.items)), ...settings.pages]
  it.each(entries.map((e) => [e.to, e] as const))('%s has a page and a known permission', (to, e) => {
    expect(route(to!)).toBe(true)
    if (e.permission) expect(permissions).toContain(e.permission)
  })
  it('has every settings page in a group', () => {
    for (const p of settings.pages) expect(settings.groups.map((g) => g.id)).toContain(p.group)
  })
})
