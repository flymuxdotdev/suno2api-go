import { createFileRoute } from '@tanstack/react-router'
import { requirePermission } from '@/lib/session'

export const Route = createFileRoute('/_authenticated/system-settings')({
  beforeLoad: ({ context }) =>
    requirePermission(context.queryClient, 'setting:read'),
})
