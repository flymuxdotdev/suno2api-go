import { useMutation, useQueryClient } from '@tanstack/react-query'
import {
  deleteRoleMutation,
  listRolesQueryKey,
} from '@/client/@tanstack/react-query.gen'
import type { RoleOut } from '@/client/types.gen'
import { Trans, useTranslation } from 'react-i18next'
import { toast } from 'sonner'
import { ConfirmDialog } from '@/components/confirm-dialog'

type RoleDeleteDialogProps = {
  open: boolean
  onOpenChange: (open: boolean) => void
  role: RoleOut
}

export function RoleDeleteDialog({
  open,
  onOpenChange,
  role,
}: RoleDeleteDialogProps) {
  const { t } = useTranslation()
  const queryClient = useQueryClient()

  // No onError: the global handler toasts the translated error
  // (role_in_use, role_builtin, ...).
  const deleteRole = useMutation({
    ...deleteRoleMutation(),
    onSuccess: async () => {
      await queryClient.invalidateQueries({ queryKey: listRolesQueryKey() })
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
      handleConfirm={() => deleteRole.mutate({ path: { role_id: role.id } })}
    />
  )
}
