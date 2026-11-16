import { useMutation, useQueryClient } from '@tanstack/react-query'
import { useNavigate } from '@tanstack/react-router'
import { logoutMutation } from '@/client/@tanstack/react-query.gen'
import { useTranslation } from 'react-i18next'
import { ConfirmDialog } from '@/components/confirm-dialog'

interface SignOutDialogProps {
  open: boolean
  onOpenChange: (open: boolean) => void
}

export function SignOutDialog({ open, onOpenChange }: SignOutDialogProps) {
  const { t } = useTranslation()
  const navigate = useNavigate()
  const queryClient = useQueryClient()

  const logout = useMutation({
    ...logoutMutation(),
    // A 401 here only means the session was already gone; no error toast.
    meta: { skipSessionCheck: true },
    onError: () => {},
    onSettled: async () => {
      // Signed out even if the request failed (e.g. the session had already
      // expired): leave the signed-in pages first, then drop the old user's
      // cached data (reset, not clear: the sign-in page's own queries are
      // active and must refetch rather than lose their data).
      onOpenChange(false)
      await navigate({ to: '/sign-in', replace: true })
      await queryClient.resetQueries()
    },
  })

  return (
    <ConfirmDialog
      open={open}
      onOpenChange={onOpenChange}
      title={t('Sign out')}
      desc={t(
        'Are you sure you want to sign out? You will need to sign in again to access your account.'
      )}
      confirmText={t('Sign out')}
      destructive
      isLoading={logout.isPending}
      handleConfirm={() => logout.mutate({})}
      className='sm:max-w-sm'
    />
  )
}
