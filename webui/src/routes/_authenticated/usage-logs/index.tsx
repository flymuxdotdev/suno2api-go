import { createFileRoute } from '@tanstack/react-router'
import { requirePermission } from '@/lib/session'
import { UsageLogs } from '@/features/usage-logs'

export const Route = createFileRoute('/_authenticated/usage-logs/')({
  beforeLoad: ({ context }) =>
    requirePermission(context.queryClient, 'usage:read'),
  component: UsageLogs,
})
