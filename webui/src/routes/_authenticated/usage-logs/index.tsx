import { createFileRoute } from '@tanstack/react-router'
import { msg } from '@/i18n/msg'
import { ScrollText } from 'lucide-react'
import { requirePermission } from '@/lib/session'
import { PlaceholderPage } from '@/components/placeholder-page'

export const Route = createFileRoute('/_authenticated/usage-logs/')({
  beforeLoad: ({ context }) =>
    requirePermission(context.queryClient, 'usage:read'),
  component: () => (
    <PlaceholderPage
      icon={<ScrollText />}
      title={msg('Usage Logs')}
      description={msg(
        'Every call to the gateway: the key and account, model and operation, status and latency, songs and credits, and why a call failed.'
      )}
    />
  ),
})
