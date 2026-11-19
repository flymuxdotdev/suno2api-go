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
// the matching routes enforce the same permission in `beforeLoad`. One flat
// menu, as in kiro2api: a settings area that outgrows the System Settings
// page gets its own item in the group it belongs to, not a nested sidebar.
// The profile is in the account menu at the foot of the sidebar, not here.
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
        // Next to the dashboard, as kiro2api pairs its overview and logs.
        {
          title: msg('Usage Logs'),
          url: '/usage-logs',
          icon: ScrollText,
          permission: 'usage:read',
        },
      ],
    },
    {
      title: msg('Resources'),
      items: [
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
      ],
    },
    {
      // How calls reach Suno (kiro2api's 调度路由 group).
      title: msg('Routing'),
      items: [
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
      ],
    },
    {
      title: msg('Administration'),
      items: [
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
