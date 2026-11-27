import { useMutation, useQueryClient } from '@tanstack/react-query'
import {
  deleteRoleMutation,
  listRolesQueryKey,
} from '@/client/@tanstack/react-query.gen'
import type { Role } from '@/client/types.gen'
import { Trans, useTranslation } from 'react-i18next'
import { toast } from 'sonner'
import { ConfirmDialog } from '@/components/confirm-dialog'
import { useInvalidateUsers } from '@/features/users/api'

type RoleDeleteDialogProps = {
  open: boolean
  onOpenChange: (open: boolean) => void
  role: Role
}

export function RoleDeleteDialog({
  open,
  onOpenChange,
  role,
}: RoleDeleteDialogProps) {
  const { t } = useTranslation()
  const queryClient = useQueryClient()
  const invalidateUsers = useInvalidateUsers()

  // No onError: the global handler toasts the translated error
  // (role_in_use, role_builtin, ...).
  const deleteRole = useMutation({
    ...deleteRoleMutation(),
    onSuccess: async () => {
      await Promise.all([
        queryClient.invalidateQueries({ queryKey: listRolesQueryKey() }),
        invalidateUsers(),
      ])
      toast.success(t('Role deleted'))
      onOpenChange(false)
    },
  })

  return (
    <ConfirmDialog
      open={open}
      onOpenChange={onOpenChange}
      title={t('Delete role')}
      desc={
        <div className='space-y-2'>
          <p>
            <Trans
              i18nKey='Delete the role <bold>{{name}}</bold>? This cannot be undone.'
              values={{ name: role.name }}
              components={{ bold: <span className='font-semibold' /> }}
            />
          </p>
          {role.userCount > 0 && (
            <p className='text-destructive'>
              {t(
                'It is still assigned to {{count}} users; remove it from them first.',
                { count: role.userCount }
              )}
            </p>
          )}
        </div>
      }
      confirmText={t('Delete')}
      destructive
      isLoading={deleteRole.isPending}
      handleConfirm={() => deleteRole.mutate({ path: { id: role.id } })}
    />
  )
}
