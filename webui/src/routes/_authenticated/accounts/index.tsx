import { createFileRoute } from '@tanstack/react-router'
import { msg } from '@/i18n/msg'
import { Server } from 'lucide-react'
import { requirePermission } from '@/lib/session'
import { PlaceholderPage } from '@/components/placeholder-page'

export const Route = createFileRoute('/_authenticated/accounts/')({
  beforeLoad: ({ context }) =>
    requirePermission(context.queryClient, 'account:read'),
  component: () => (
    <PlaceholderPage
      icon={<Server />}
      title={msg('Accounts')}
      description={msg(
        'Upstream Suno accounts: import and sign-in, credits and plan, health and cooldowns, enabling and scheduling.'
      )}
    />
  ),
})
