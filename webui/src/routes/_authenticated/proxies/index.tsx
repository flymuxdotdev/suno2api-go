import { createFileRoute } from '@tanstack/react-router'
import { requirePermission } from '@/lib/session'
import { Proxies } from '@/features/proxies'

export const Route = createFileRoute('/_authenticated/proxies/')({
  beforeLoad: ({ context }) =>
    requirePermission(context.queryClient, 'proxy:read'),
  component: Proxies,
})
