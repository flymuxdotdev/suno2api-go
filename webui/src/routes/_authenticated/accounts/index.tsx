import { createFileRoute } from '@tanstack/react-router'
import { requirePermission } from '@/lib/session'
import { Accounts } from '@/features/accounts'

export const Route = createFileRoute('/_authenticated/accounts/')({
  beforeLoad: ({ context }) =>
    requirePermission(context.queryClient, 'account:read'),
  component: Accounts,
})
