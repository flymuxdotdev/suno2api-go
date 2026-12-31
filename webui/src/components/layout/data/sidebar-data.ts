import { msg } from '@/i18n/msg'
import {
  AccountsIcon,
  AceAccountsIcon,
  ApiKeysIcon,
  GroupsIcon,
  OverviewIcon,
  ProxiesIcon,
  RolesIcon,
  SettingsIcon,
  UsageLogsIcon,
  UsersIcon,
} from '@/components/nav-icons'
import { type SidebarData } from '../types'

// Titles are i18n keys (see `msg`); they are translated where rendered.
// Items with a `permission` are hidden from users without it (useNavGroups);
// the matching routes enforce the same permission in `beforeLoad`. Grouped
// into three clear sections: overview, gateway resources, and administration.
// The profile is in the account menu at the foot of the sidebar, not here.
export const sidebarData: SidebarData = {
  navGroups: [
    {
      title: msg('Overview'),
      items: [
        {
          title: msg('Dashboard'),
          url: '/',
          icon: OverviewIcon,
        },
        {
          title: msg('Usage Logs'),
          url: '/usage-logs',
          icon: UsageLogsIcon,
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
          icon: AccountsIcon,
          permission: 'account:read',
        },
        {
          title: msg('ACE Accounts'),
          url: '/ace-accounts',
          icon: AceAccountsIcon,
          permission: 'account:read',
        },
        {
          title: msg('API Keys'),
          url: '/api-keys',
          icon: ApiKeysIcon,
          permission: 'api_key:read',
        },
        {
          title: msg('Groups'),
          url: '/groups',
          icon: GroupsIcon,
          permission: 'group:read',
        },
        {
          title: msg('Proxies'),
          url: '/proxies',
          icon: ProxiesIcon,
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
          icon: UsersIcon,
          permission: 'user:read',
        },
        {
          title: msg('Role Management'),
          url: '/roles',
          icon: RolesIcon,
          permission: 'role:read',
        },
        {
          title: msg('System Settings'),
          url: '/system-settings',
          icon: SettingsIcon,
          permission: 'setting:read',
        },
      ],
    },
  ],
}
