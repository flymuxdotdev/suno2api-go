import { createFileRoute } from '@tanstack/react-router'
import { requirePermission } from '@/lib/session'
import { ApiKeys } from '@/features/api-keys'

export const Route = createFileRoute('/_authenticated/api-keys/')({
  beforeLoad: ({ context }) =>
    requirePermission(context.queryClient, 'api_key:read'),
  component: ApiKeys,
})
