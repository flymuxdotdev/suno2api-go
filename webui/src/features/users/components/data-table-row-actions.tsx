import { useMutation } from '@tanstack/react-query'
import { type Row } from '@tanstack/react-table'
import { updateUserMutation } from '@/client/@tanstack/react-query.gen'
import { type AdminUser } from '@/client/types.gen'
import {
  KeyRound,
  MoreHorizontal,
  UserCheck,
  UserPen,
  UserX,
} from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'
import { Button } from '@/components/ui/button'
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from '@/components/ui/dropdown-menu'
import { useInvalidateUsers } from '../api'
import { useUsers } from './users-provider'

type DataTableRowActionsProps = {
  row: Row<AdminUser>
}

// Only rendered for users with `user:update` (see getUsersColumns).
export function DataTableRowActions({ row }: DataTableRowActionsProps) {
  const { t } = useTranslation()
  const { setOpen, setCurrentRow } = useUsers()
  const invalidateUsers = useInvalidateUsers()
  const user = row.original

  // Enabling is harmless, so it needs no confirmation (disabling does).
  const enable = useMutation({
    ...updateUserMutation(),
    onSuccess: async () => {
      toast.success(t('{{email}} has been enabled.', { email: user.email }))
      await invalidateUsers()
    },
  })

  const openDialog = (dialog: 'edit' | 'disable' | 'reset-totp') => {
    setCurrentRow(user)
    setOpen(dialog)
  }

  return (
    <DropdownMenu modal={false}>
      <DropdownMenuTrigger asChild>
        <Button
          variant='ghost'
          size='icon'
          className='size-7 data-[state=open]:bg-muted'
        >
          <MoreHorizontal className='size-4' />
          <span className='sr-only'>
            {t('Actions for {{email}}', { email: user.email })}
          </span>
        </Button>
      </DropdownMenuTrigger>
      <DropdownMenuContent align='end' className='w-44'>
        <DropdownMenuItem onClick={() => openDialog('edit')}>
          <UserPen />
          {t('Edit')}
        </DropdownMenuItem>
        {user.status === 'active' ? (
          <DropdownMenuItem onClick={() => openDialog('disable')}>
            <UserX />
            {t('Disable')}
          </DropdownMenuItem>
        ) : (
          <DropdownMenuItem
            disabled={enable.isPending}
            onClick={() =>
              enable.mutate({
                path: { id: user.id },
                body: { status: 'active' },
              })
            }
          >
            <UserCheck />
            {t('Enable')}
          </DropdownMenuItem>
        )}
        {user.totpEnabled && (
          <>
            <DropdownMenuSeparator />
            <DropdownMenuItem
              onClick={() => openDialog('reset-totp')}
              variant='destructive'
            >
              <KeyRound />
              {t('Reset 2FA')}
            </DropdownMenuItem>
          </>
        )}
      </DropdownMenuContent>
    </DropdownMenu>
  )
}
