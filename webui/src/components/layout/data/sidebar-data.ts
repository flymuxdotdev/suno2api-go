import { msg } from '@/i18n/msg'
import {
  LayoutDashboard,
  ShieldCheck,
  SlidersHorizontal,
  UserRound,
  Users,
} from 'lucide-react'
import { settingsNavGroups } from '@/features/system-settings/sections'
import { type SidebarData } from '../types'

// Titles are i18n keys (see `msg`); they are translated where rendered.
// Items with a `permission` are hidden from users without it (useNavGroups);
// the matching routes enforce the same permission in `beforeLoad`. `views`
// replace the root navigation on their pages (as flymux does for settings).
export const sidebarData: SidebarData = {
  navGroups: [
    {
      title: msg('General'),
      items: [
        {
          title: msg('Dashboard'),
          url: '/',
          icon: LayoutDashboard,
        },
      ],
    },
    {
      title: msg('Personal'),
      items: [
        // Password and two-factor live on the profile page too.
        {
          title: msg('Profile'),
          url: '/profile',
          icon: UserRound,
        },
      ],
    },
    {
      title: msg('Administration'),
      items: [
        {
          title: msg('Users'),
          url: '/users',
          icon: Users,
          permission: 'user:read',
        },
        {
          title: msg('Roles'),
          url: '/roles',
          icon: ShieldCheck,
          permission: 'role:read',
        },
        {
          title: msg('System Settings'),
          url: '/system-settings',
          icon: SlidersHorizontal,
          permission: 'setting:read',
        },
      ],
    },
  ],
  views: [
    {
      title: msg('System Settings'),
      url: '/system-settings',
      backLabel: msg('Back to dashboard'),
      backUrl: '/',
      navGroups: settingsNavGroups,
    },
  ],
}
