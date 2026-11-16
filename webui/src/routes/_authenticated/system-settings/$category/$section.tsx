import { createFileRoute, redirect } from '@tanstack/react-router'
import { SystemSettings } from '@/features/system-settings'
import { findSettingsSection } from '@/features/system-settings/sections'

export const Route = createFileRoute(
  '/_authenticated/system-settings/$category/$section'
)({
  beforeLoad: ({ params }) => {
    if (!findSettingsSection(params.category, params.section)) {
      throw redirect({ to: '/system-settings', replace: true })
    }
  },
  component: SystemSettings,
})
