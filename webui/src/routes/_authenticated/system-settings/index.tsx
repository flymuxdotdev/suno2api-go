import { createFileRoute, redirect } from '@tanstack/react-router'
import { SETTINGS_CATEGORIES } from '@/features/system-settings/sections'

const [first] = SETTINGS_CATEGORIES

export const Route = createFileRoute('/_authenticated/system-settings/')({
  beforeLoad: () => {
    throw redirect({
      to: '/system-settings/$category/$section',
      params: { category: first.id, section: first.sections[0].id },
      replace: true,
    })
  },
})
