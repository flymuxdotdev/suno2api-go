import { createFileRoute } from '@tanstack/react-router'
import { requirePermission } from '@/lib/session'
import { Roles } from '@/features/roles'

export const Route = createFileRoute('/_authenticated/roles/')({
  beforeLoad: ({ context }) =>
    requirePermission(context.queryClient, 'role:read'),
  component: Roles,
})
