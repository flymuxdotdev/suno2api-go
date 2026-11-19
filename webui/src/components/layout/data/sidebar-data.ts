import { msg } from '@/i18n/msg'
import {
  KeyRound,
  Cpu,
  FolderTree,
  Gauge,
  Globe,
  LayoutDashboard,
  ScrollText,
  Server,
  ShieldCheck,
  SlidersHorizontal,
  Users,
} from 'lucide-react'
import { type SidebarData } from '../types'

// Titles are i18n keys (see `msg`); they are translated where rendered.
// Items with a `permission` are hidden from users without it (useNavGroups);
// the matching routes enforce the same permission in `beforeLoad`. One
// column without group headings: overview, resources, routing, then
// administration. A settings area that outgrows the System Settings page
// gets its own item here, not a nested sidebar. The profile is in the
// account menu at the foot of the sidebar, not here.
export const sidebarData: SidebarData = {
  navGroups: [
    {
      items: [
        {
          title: msg('Dashboard'),
          url: '/',
          icon: LayoutDashboard,
        },
        {
          title: msg('Usage Logs'),
          url: '/usage-logs',
          icon: ScrollText,
          permission: 'usage:read',
        },
        {
          title: msg('Accounts'),
          url: '/accounts',
          icon: Server,
          permission: 'account:read',
        },
        {
          title: msg('API Keys'),
          url: '/api-keys',
          icon: KeyRound,
          permission: 'api_key:read',
        },
        {
          title: msg('Group Management'),
          url: '/groups',
          icon: FolderTree,
          permission: 'group:read',
        },
        {
          title: msg('Dispatch Policy'),
          url: '/dispatch',
          icon: Gauge,
          permission: 'setting:read',
        },
        {
          title: msg('Model Settings'),
          url: '/models',
          icon: Cpu,
          permission: 'setting:read',
        },
        {
          title: msg('Proxies'),
          url: '/proxies',
          icon: Globe,
          permission: 'proxy:read',
        },
        {
          title: msg('User Management'),
          url: '/users',
          icon: Users,
          permission: 'user:read',
        },
        {
          title: msg('Role Management'),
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
}
