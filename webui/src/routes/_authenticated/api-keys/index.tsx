import { createFileRoute } from '@tanstack/react-router'
import { msg } from '@/i18n/msg'
import { KeyRound } from 'lucide-react'
import { requirePermission } from '@/lib/session'
import { PlaceholderPage } from '@/components/placeholder-page'

export const Route = createFileRoute('/_authenticated/api-keys/')({
  beforeLoad: ({ context }) =>
    requirePermission(context.queryClient, 'api_key:read'),
  component: () => (
    <PlaceholderPage
      icon={<KeyRound />}
      title={msg('API Keys')}
      description={msg(
        'Client keys for calling the gateway: issue, rotate and disable them, and set their quotas.'
      )}
    />
  ),
})
