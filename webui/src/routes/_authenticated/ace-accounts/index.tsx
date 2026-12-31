import { createFileRoute } from '@tanstack/react-router'
import { requirePermission } from '@/lib/session'
import { AceAccounts } from '@/features/ace-accounts'

export const Route = createFileRoute('/_authenticated/ace-accounts/')({
  beforeLoad: ({ context }) =>
    requirePermission(context.queryClient, 'account:read'),
  component: AceAccounts,
})
