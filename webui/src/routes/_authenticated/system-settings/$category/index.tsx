import { createFileRoute, redirect } from '@tanstack/react-router'
import { SETTINGS_CATEGORIES } from '@/features/system-settings/sections'

// A category opens on its first section.
export const Route = createFileRoute(
  '/_authenticated/system-settings/$category/'
)({
  beforeLoad: ({ params }) => {
    const category = SETTINGS_CATEGORIES.find((c) => c.id === params.category)
    if (!category) {
      throw redirect({ to: '/system-settings', replace: true })
    }
    throw redirect({
      to: '/system-settings/$category/$section',
      params: { category: category.id, section: category.sections[0].id },
      replace: true,
    })
  },
})
