import { createFileRoute } from '@tanstack/react-router'
import { msg } from '@/i18n/msg'
import { FolderTree } from 'lucide-react'
import { requirePermission } from '@/lib/session'
import { PlaceholderPage } from '@/components/placeholder-page'

export const Route = createFileRoute('/_authenticated/groups/')({
  beforeLoad: ({ context }) =>
    requirePermission(context.queryClient, 'group:read'),
  component: () => (
    <PlaceholderPage
      icon={<FolderTree />}
      title={msg('Group Management')}
      description={msg(
        'Groups tie API keys to a set of upstream accounts: which accounts a key may use, its models and its pricing.'
      )}
    />
  ),
})
