import { useMutation } from '@tanstack/react-query'
import { updateUserMutation } from '@/client/@tanstack/react-query.gen'
import { type AdminUser } from '@/client/types.gen'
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
        </>
      )}
    </>
  )
}

type RowDialogProps = {
  open: boolean
  onClose: () => void
  user: AdminUser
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
          path: { id: user.id },
          body: { status: 'disabled' },
        })
      }
    />
  )
}
