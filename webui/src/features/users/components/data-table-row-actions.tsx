import { DotsHorizontalIcon } from '@radix-ui/react-icons'
import { useMutation } from '@tanstack/react-query'
import { type Row } from '@tanstack/react-table'
import { updateUserMutation } from '@/client/@tanstack/react-query.gen'
import { type AdminUserOut } from '@/client/types.gen'
import { KeyRound, UserCheck, UserPen, UserX } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'
import { Button } from '@/components/ui/button'
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuSeparator,
  DropdownMenuShortcut,
  DropdownMenuTrigger,
} from '@/components/ui/dropdown-menu'
import { useInvalidateUsers } from '../api'
import { useUsers } from './users-provider'

type DataTableRowActionsProps = {
  row: Row<AdminUserOut>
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
          className='flex h-8 w-8 p-0 data-[state=open]:bg-muted'
        >
          <DotsHorizontalIcon className='h-4 w-4' />
          <span className='sr-only'>
            {t('Actions for {{email}}', { email: user.email })}
          </span>
        </Button>
      </DropdownMenuTrigger>
      <DropdownMenuContent align='end' className='w-44'>
        <DropdownMenuItem onClick={() => openDialog('edit')}>
          {t('Edit')}
          <DropdownMenuShortcut>
            <UserPen size={16} />
          </DropdownMenuShortcut>
        </DropdownMenuItem>
        {user.status === 'active' ? (
          <DropdownMenuItem onClick={() => openDialog('disable')}>
            {t('Disable')}
            <DropdownMenuShortcut>
              <UserX size={16} />
            </DropdownMenuShortcut>
          </DropdownMenuItem>
        ) : (
          <DropdownMenuItem
            disabled={enable.isPending}
            onClick={() =>
              enable.mutate({
                path: { user_id: user.id },
                body: { status: 'active' },
              })
            }
          >
            {t('Enable')}
            <DropdownMenuShortcut>
              <UserCheck size={16} />
            </DropdownMenuShortcut>
          </DropdownMenuItem>
        )}
        {user.totpEnabled && (
          <>
            <DropdownMenuSeparator />
            <DropdownMenuItem
              onClick={() => openDialog('reset-totp')}
              className='text-red-500!'
            >
              {t('Reset 2FA')}
              <DropdownMenuShortcut>
                <KeyRound size={16} />
              </DropdownMenuShortcut>
            </DropdownMenuItem>
          </>
        )}
      </DropdownMenuContent>
    </DropdownMenu>
  )
}
