import { Plus } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { useCan } from '@/lib/session'
import { Button } from '@/components/ui/button'
import { useUsers } from './users-provider'

export function UsersPrimaryButtons() {
  const { t } = useTranslation()
  const can = useCan()
  const { setOpen } = useUsers()

  if (!can('user:create')) return null

  return (
    <Button size='sm' onClick={() => setOpen('create')}>
      <Plus />
      {t('Add User')}
    </Button>
  )
}
