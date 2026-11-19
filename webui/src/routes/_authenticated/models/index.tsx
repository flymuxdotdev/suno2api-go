import { createFileRoute } from '@tanstack/react-router'
import { msg } from '@/i18n/msg'
import { Cpu } from 'lucide-react'
import { requirePermission } from '@/lib/session'
import { PlaceholderPage } from '@/components/placeholder-page'

export const Route = createFileRoute('/_authenticated/models/')({
  beforeLoad: ({ context }) =>
    requirePermission(context.queryClient, 'setting:read'),
  component: () => (
    <PlaceholderPage
      icon={<Cpu />}
      title={msg('Model Settings')}
      description={msg(
        'The Suno models offered to clients: aliases, which versions are enabled, and their limits.'
      )}
    />
  ),
})
