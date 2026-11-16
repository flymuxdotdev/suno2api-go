import { useMutation } from '@tanstack/react-query'
import {
  resetUserTotpMutation,
  updateUserMutation,
} from '@/client/@tanstack/react-query.gen'
import { type AdminUserOut } from '@/client/types.gen'
import { AlertTriangle } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'
import { ConfirmDialog } from '@/components/confirm-dialog'
import { useInvalidateUsers } from '../api'
import { UsersActionDialog } from './users-action-dialog'
import { useUsers } from './users-provider'

export function UsersDialogs() {
  const { open, setOpen, currentRow, setCurrentRow } = useUsers()

  // Keep the row until the close animation is over.
  const closeRowDialog = () => {
    setOpen(null)
    setTimeout(() => setCurrentRow(null), 500)
  }

  return (
    <>
      <UsersActionDialog
        key='user-create'
        open={open === 'create'}
        onOpenChange={(state) => setOpen(state ? 'create' : null)}
      />

      {currentRow && (
        <>
          <UsersActionDialog
            key={`user-edit-${currentRow.id}`}
            open={open === 'edit'}
            onOpenChange={(state) => !state && closeRowDialog()}
            currentRow={currentRow}
          />
          <DisableUserDialog
            open={open === 'disable'}
            onClose={closeRowDialog}
            user={currentRow}
          />
          <ResetTotpDialog
            open={open === 'reset-totp'}
            onClose={closeRowDialog}
            user={currentRow}
          />
        </>
      )}
    </>
  )
}

type RowDialogProps = {
  open: boolean
  onClose: () => void
  user: AdminUserOut
}

function DisableUserDialog({ open, onClose, user }: RowDialogProps) {
  const { t } = useTranslation()
  const invalidateUsers = useInvalidateUsers()
  // Errors (cannot_disable_self, last_superadmin, ...) get the global toast.
  const disable = useMutation({
    ...updateUserMutation(),
    onSuccess: async () => {
      toast.success(t('{{email}} has been disabled.', { email: user.email }))
      onClose()
      await invalidateUsers()
    },
  })

  return (
    <ConfirmDialog
      open={open}
      onOpenChange={(state) => !state && onClose()}
      title={t('Disable user')}
      desc={t(
        '{{email}} will be signed out and can no longer sign in until the account is enabled again.',
        { email: user.email }
      )}
      confirmText={t('Disable')}
      destructive
      isLoading={disable.isPending}
      handleConfirm={() =>
        disable.mutate({
          path: { user_id: user.id },
          body: { status: 'disabled' },
        })
      }
    />
  )
}

function ResetTotpDialog({ open, onClose, user }: RowDialogProps) {
  const { t } = useTranslation()
  const invalidateUsers = useInvalidateUsers()
  const reset = useMutation({
    ...resetUserTotpMutation(),
    onSuccess: async () => {
      toast.success(
        t('Two-factor authentication was reset for {{email}}.', {
          email: user.email,
        })
      )
      onClose()
      await invalidateUsers()
    },
  })

  return (
    <ConfirmDialog
      open={open}
      onOpenChange={(state) => !state && onClose()}
      title={
        <span className='text-destructive'>
          <AlertTriangle
            className='me-1 inline-block stroke-destructive'
            size={18}
          />{' '}
          {t('Reset two-factor authentication')}
        </span>
      }
      desc={t(
        'This turns off two-factor authentication for {{email}}, e.g. after they lost their device. They can sign in with just their password and set it up again.',
        { email: user.email }
      )}
      confirmText={t('Reset 2FA')}
      destructive
      isLoading={reset.isPending}
      handleConfirm={() => reset.mutate({ path: { user_id: user.id } })}
    />
  )
}
