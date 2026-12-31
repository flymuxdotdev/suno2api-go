import { MailCheck } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { Button } from '@/components/ui/button'
import { useResendVerification } from './use-resend-verification'

/** "Resend verification email" for a known address. */
export function ResendVerificationButton({ email }: { email: string }) {
  const { t } = useTranslation()
  const resend = useResendVerification()
  return (
    <Button
      type='button'
      variant='outline'
      className='h-10 w-full rounded-control'
      disabled={resend.isPending}
      onClick={() => resend.mutate({ body: { email } })}
    >
      <MailCheck />
      {t('Resend verification email')}
    </Button>
  )
}
