import { createFileRoute } from '@tanstack/react-router'
import { requirePermission } from '@/lib/session'
import { Accounts } from '@/features/accounts'

export type AccountsSearch = {
  add?: 'oauth' | 'v0'
  preset?: 'hum-cloud'
}

export const Route = createFileRoute('/_authenticated/accounts/')({
  validateSearch: (search: Record<string, unknown>): AccountsSearch => ({
    add: search.add === 'v0' || search.add === 'oauth' ? search.add : undefined,
    preset: search.preset === 'hum-cloud' ? 'hum-cloud' : undefined,
  }),
  beforeLoad: ({ context }) =>
    requirePermission(context.queryClient, 'account:read'),
  component: Accounts,
})
