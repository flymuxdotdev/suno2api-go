import { type ElementType, type ReactNode } from 'react'
import type { AuthSettings } from '@/client/types.gen'
import { msg } from '@/i18n/msg'
import { Shield } from 'lucide-react'
import { type NavGroup, type NavItem } from '@/components/layout/types'
import { AuthSettingsForm } from './auth-settings-form'

/** GET /admin/settings with the backend's defaults filled in. */
type LoadedSettings = {
  auth: Required<AuthSettings>
}

type SectionProps = { settings: LoadedSettings; readOnly: boolean }

type SettingsSection = {
  /** URL segment */
  id: string
  /** i18n key; the page title and the sidebar item */
  title: string
  render: (props: SectionProps) => ReactNode
}

type SettingsCategory = {
  /** URL segment */
  id: string
  /** i18n key */
  title: string
  icon: ElementType
  sections: [SettingsSection, ...SettingsSection[]]
}

/**
 * The system settings, as flymux lays them out: categories in the settings
 * sidebar, each with one or more sections, one section per page at
 * /system-settings/<category>/<section>. A new section is an entry here.
 * Keep a category to one page until it outgrows it: related fields go in
 * groups on that page rather than in more sections.
 */
export const SETTINGS_CATEGORIES: [SettingsCategory, ...SettingsCategory[]] = [
  {
    id: 'auth',
    title: msg('Authentication'),
    icon: Shield,
    sections: [
      {
        id: 'registration',
        title: msg('Registration and sign-in'),
        render: ({ settings, readOnly }) => (
          <AuthSettingsForm settings={settings.auth} readOnly={readOnly} />
        ),
      },
    ],
  },
]

export function findSettingsSection(categoryId: string, sectionId: string) {
  const category = SETTINGS_CATEGORIES.find((c) => c.id === categoryId)
  const section = category?.sections.find((s) => s.id === sectionId)
  return category && section ? { category, section } : undefined
}

/**
 * The settings sidebar: a category with several sections is a collapsible
 * with a link per section; one with a single section is just that link.
 */
export const settingsNavGroups: NavGroup[] = [
  {
    title: msg('System Settings'),
    items: SETTINGS_CATEGORIES.map((category): NavItem => {
      const links = category.sections.map((section) => ({
        title: section.title,
        url: `/system-settings/${category.id}/${section.id}`,
      }))
      if (links.length === 1) return { ...links[0], icon: category.icon }
      return { title: category.title, icon: category.icon, items: links }
    }),
  },
]
