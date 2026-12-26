import { usePreferences } from '@aurimasniekis/ts-x-ui/preferences'
import { AccentPicker, PresetPicker } from '@aurimasniekis/ts-x-ui/presets'
import { AppearancePage, SettingsSection } from '@aurimasniekis/ts-x-ui/settings'
import { useTheme } from '@aurimasniekis/ts-x-ui/theme'
import { createFileRoute } from '@tanstack/react-router'
import { look } from '@/theme'

export const Route = createFileRoute('/_app/settings/appearance')({
  component: () => <AppearancePage sections={{ theme: null, density: (own) => <>{own}<Look /></> }} />,
})

function Look() {
  const { preset, accent } = usePreferences(look, (s) => s)
  const { setMode } = useTheme()
  return (
    <>
      <SettingsSection title="Accent" description="Buttons, links and what is selected.">
        <AccentPicker value={accent} onValueChange={(accent) => look.set({ accent })} />
      </SettingsSection>
      <SettingsSection title="Theme" description="A theme is made for dark or light, and switches to it." bare>
        <PresetPicker
          value={preset}
          onValueChange={(p) => {
            look.set({ preset: p?.id })
            if (p) setMode(p.mode)
          }}
        />
      </SettingsSection>
    </>
  )
}
