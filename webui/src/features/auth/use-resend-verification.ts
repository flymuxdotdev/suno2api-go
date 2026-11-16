import { useMutation } from '@tanstack/react-query'
import { resendVerificationMutation } from '@/client/@tanstack/react-query.gen'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

/** Sends a new verification email (the API always answers 204). */
export function useResendVerification() {
  const { t } = useTranslation()
  return useMutation({
    ...resendVerificationMutation(),
    onSuccess: () =>
      toast.success(
        t('If the account needs it, a new verification email is on its way.')
      ),
  })
}
