import { createFileRoute } from '@tanstack/react-router'
import { requirePermission } from '@/lib/session'
import { Groups } from '@/features/groups'

export const Route = createFileRoute('/_authenticated/groups/')({
  beforeLoad: ({ context }) =>
    requirePermission(context.queryClient, 'group:read'),
  component: Groups,
})
