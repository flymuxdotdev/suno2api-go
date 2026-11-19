import { createFileRoute } from '@tanstack/react-router'
import { msg } from '@/i18n/msg'
import { Globe } from 'lucide-react'
import { requirePermission } from '@/lib/session'
import { PlaceholderPage } from '@/components/placeholder-page'

export const Route = createFileRoute('/_authenticated/proxies/')({
  beforeLoad: ({ context }) =>
    requirePermission(context.queryClient, 'proxy:read'),
  component: () => (
    <PlaceholderPage
      icon={<Globe />}
      title={msg('Proxies')}
      description={msg(
        'The outbound proxies accounts reach Suno through: one shared list, health and exit-IP checks, and which accounts use each proxy.'
      )}
    />
  ),
})
