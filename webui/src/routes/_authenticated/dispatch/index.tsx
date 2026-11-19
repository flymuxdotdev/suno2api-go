import { createFileRoute } from '@tanstack/react-router'
import { msg } from '@/i18n/msg'
import { Gauge } from 'lucide-react'
import { requirePermission } from '@/lib/session'
import { PlaceholderPage } from '@/components/placeholder-page'

export const Route = createFileRoute('/_authenticated/dispatch/')({
  beforeLoad: ({ context }) =>
    requirePermission(context.queryClient, 'setting:read'),
  component: () => (
    <PlaceholderPage
      icon={<Gauge />}
      title={msg('Dispatch Policy')}
      description={msg(
        'How requests pick an upstream account: priority or balanced, retries and failover, cooldowns after rate limits or captchas.'
      )}
    />
  ),
})
