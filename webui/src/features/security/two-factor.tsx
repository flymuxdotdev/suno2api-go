import { useState } from 'react'
import { format } from 'date-fns'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import {
  disableTotpMutation,
  enableTotpMutation,
  getMeQueryKey,
  getTotpStatusOptions,
  getTotpStatusQueryKey,
  startTotpSetupMutation,
} from '@/client/@tanstack/react-query.gen'
import type { TotpSetup } from '@/client/types.gen'
import { dateLocale } from '@/i18n/languages'
import { Copy, Loader2, ShieldCheck } from 'lucide-react'
import { QRCodeSVG } from 'qrcode.react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'
import { apiErrorMessage, hasErrorCode } from '@/lib/api-error'
import { copyText } from '@/lib/clipboard'
import { handleServerError } from '@/lib/handle-server-error'
import { Alert, AlertDescription, AlertTitle } from '@/components/ui/alert'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from '@/components/ui/dialog'
import {
  InputOTP,
  InputOTPGroup,
  InputOTPSeparator,
  InputOTPSlot,
} from '@/components/ui/input-otp'
import { Label } from '@/components/ui/label'
import { PasswordInput } from '@/components/password-input'
import { TitledCard } from '@/components/titled-card'

/** 2FA status and the enable / disable flows, as a card on the profile page. */
export function TwoFactorCard() {
  const { t } = useTranslation()
  const status = useQuery(getTotpStatusOptions())
  const enabled = status.data?.enabled
  return (
    <TitledCard
      icon={<ShieldCheck />}
      title={
        <>
          {t('Two-factor authentication')}
          {enabled !== undefined && (
            <Badge
              variant={enabled ? 'default' : 'outline'}
              className='rounded-full'
            >
              {enabled ? t('On') : t('Off')}
            </Badge>
          )}
        </>
      }
      description={t('Protect your account with two-factor authentication.')}
    >
      <TwoFactorBody />
    </TitledCard>
  )
}

function TwoFactorBody() {
  const { t, i18n } = useTranslation()
  const queryClient = useQueryClient()
  const status = useQuery(getTotpStatusOptions())
  const [setup, setSetup] = useState<TotpSetup | null>(null)
  const [recoveryCodes, setRecoveryCodes] = useState<string[] | null>(null)
  const [disabling, setDisabling] = useState(false)

  const refresh = () =>
    Promise.all([
      queryClient.invalidateQueries({ queryKey: getTotpStatusQueryKey() }),
      queryClient.invalidateQueries({ queryKey: getMeQueryKey() }),
    ])

  const start = useMutation({
    ...startTotpSetupMutation(),
    onSuccess: setSetup,
  })

  if (recoveryCodes) {
    return (
      <RecoveryCodes
        codes={recoveryCodes}
        onDone={() => setRecoveryCodes(null)}
      />
    )
  }

  if (setup) {
    return (
      <SetupStep
        setup={setup}
        onCancel={() => setSetup(null)}
        onRestart={() => start.mutate({})}
        onEnabled={async (codes) => {
          setSetup(null)
          setRecoveryCodes(codes)
          await refresh()
        }}
      />
    )
  }

  if (status.isPending) {
    return <Loader2 className='animate-spin text-muted-foreground' />
  }
  if (status.isError) {
    return (
      <p className='text-sm text-destructive'>
        {apiErrorMessage(status.error)}
      </p>
    )
  }

  const { enabled, enabledAt, recoveryCodesRemaining } = status.data
  const locale = dateLocale(i18n.resolvedLanguage)

  return (
    <div className='space-y-4'>
      <div className='flex flex-col gap-4 sm:flex-row sm:items-center sm:justify-between'>
        <div className='space-y-1 text-sm text-muted-foreground'>
          <p>
            {enabled
              ? enabledAt
                ? t('Enabled on {{date}}.', {
                    date: format(new Date(enabledAt), 'PPP', { locale }),
                  })
                : t('Enabled.')
              : t(
                  'When signing in you will also need a code from an authenticator app.'
                )}
          </p>
          {enabled && (
            <p>
              {t('Recovery codes left: {{count}}', {
                count: recoveryCodesRemaining,
              })}
            </p>
          )}
        </div>
        {enabled ? (
          <Button variant='destructive' onClick={() => setDisabling(true)}>
            {t('Disable')}
          </Button>
        ) : (
          <Button disabled={start.isPending} onClick={() => start.mutate({})}>
            {start.isPending && <Loader2 className='animate-spin' />}
            {t('Set up')}
          </Button>
        )}
      </div>
      {enabled && recoveryCodesRemaining <= 2 && (
        <Alert>
          <AlertTitle>{t('Running out of recovery codes')}</AlertTitle>
          <AlertDescription>
            {t(
              'To get new recovery codes, disable two-factor authentication and set it up again.'
            )}
          </AlertDescription>
        </Alert>
      )}
      <DisableDialog
        open={disabling}
        onOpenChange={setDisabling}
        onDisabled={refresh}
      />
    </div>
  )
}

function SetupStep({
  setup,
  onCancel,
  onRestart,
  onEnabled,
}: {
  setup: TotpSetup
  onCancel: () => void
  onRestart: () => void
  onEnabled: (recoveryCodes: string[]) => Promise<void>
}) {
  const { t } = useTranslation()
  const [code, setCode] = useState('')
  const enable = useMutation({
    ...enableTotpMutation(),
    onError: (error) => {
      setCode('')
      if (hasErrorCode(error, 'totp_setup_expired')) {
        toast.error(apiErrorMessage(error))
        onRestart()
        return
      }
      // A wrong code shows under the code input; anything else is a toast.
      if (!hasErrorCode(error, 'totp_invalid')) handleServerError(error)
    },
    onSuccess: ({ recoveryCodes }) => onEnabled(recoveryCodes),
  })

  return (
    <form
      className='space-y-6'
      onSubmit={(e) => {
        e.preventDefault()
        if (code.length === 6) enable.mutate({ body: { code } })
      }}
    >
      <ol className='list-decimal space-y-6 ps-5 text-sm'>
        <li className='space-y-3'>
          <p>
            {t(
              'Scan this QR code with an authenticator app (e.g. Google Authenticator, 1Password, Authy).'
            )}
          </p>
          <div className='w-fit rounded-md border bg-white p-3'>
            <QRCodeSVG value={setup.otpauthUri} size={176} />
          </div>
          <div className='space-y-1'>
            <p className='text-muted-foreground'>
              {t("Can't scan it? Enter this key manually:")}
            </p>
            <div className='flex items-center gap-2'>
              <code className='rounded bg-muted px-2 py-1 font-mono text-xs break-all'>
                {setup.secret}
              </code>
              <Button
                type='button'
                size='icon'
                variant='ghost'
                className='size-7'
                aria-label={t('Copy key')}
                onClick={() => copyText(setup.secret)}
              >
                <Copy />
              </Button>
            </div>
          </div>
        </li>
        <li className='space-y-3'>
          <Label htmlFor='totp-code'>
            {t('Enter the 6-digit code from the app to confirm.')}
          </Label>
          <InputOTP
            id='totp-code'
            maxLength={6}
            value={code}
            onChange={setCode}
            autoFocus
          >
            <InputOTPGroup>
              <InputOTPSlot index={0} />
              <InputOTPSlot index={1} />
              <InputOTPSlot index={2} />
            </InputOTPGroup>
            <InputOTPSeparator />
            <InputOTPGroup>
              <InputOTPSlot index={3} />
              <InputOTPSlot index={4} />
              <InputOTPSlot index={5} />
            </InputOTPGroup>
          </InputOTP>
          {hasErrorCode(enable.error, 'totp_invalid') && (
            <p className='text-destructive' role='alert'>
              {apiErrorMessage(enable.error)}
            </p>
          )}
        </li>
      </ol>
      <div className='flex gap-2'>
        <Button type='submit' disabled={code.length < 6 || enable.isPending}>
          {enable.isPending && <Loader2 className='animate-spin' />}
          {t('Enable two-factor authentication')}
        </Button>
        <Button type='button' variant='outline' onClick={onCancel}>
          {t('Cancel')}
        </Button>
      </div>
    </form>
  )
}

function RecoveryCodes({
  codes,
  onDone,
}: {
  codes: string[]
  onDone: () => void
}) {
  const { t } = useTranslation()
  return (
    <div className='space-y-4'>
      <Alert>
        <ShieldCheck />
        <AlertTitle>{t('Two-factor authentication is on')}</AlertTitle>
        <AlertDescription>
          {t(
            'Save these recovery codes somewhere safe. Each one signs you in once if you lose your authenticator. They will not be shown again.'
          )}
        </AlertDescription>
      </Alert>
      <ul className='grid max-w-md grid-cols-2 gap-2 rounded-md border bg-muted/40 p-4 font-mono text-sm'>
        {codes.map((code) => (
          <li key={code}>{code}</li>
        ))}
      </ul>
      <div className='flex gap-2'>
        <Button variant='outline' onClick={() => copyText(codes.join('\n'))}>
          <Copy />
          {t('Copy codes')}
        </Button>
        <Button onClick={onDone}>{t("I've saved them")}</Button>
      </div>
    </div>
  )
}

function DisableDialog({
  open,
  onOpenChange,
  onDisabled,
}: {
  open: boolean
  onOpenChange: (open: boolean) => void
  onDisabled: () => Promise<unknown>
}) {
  const { t } = useTranslation()
  const [password, setPassword] = useState('')
  const disable = useMutation({
    ...disableTotpMutation(),
    onError: (error) => {
      // A wrong password shows under the password input.
      if (!hasErrorCode(error, 'invalid_password')) handleServerError(error)
    },
    onSuccess: async () => {
      onOpenChange(false)
      setPassword('')
      toast.success(t('Two-factor authentication disabled.'))
      await onDisabled()
    },
  })

  return (
    <Dialog
      open={open}
      onOpenChange={(state) => {
        setPassword('')
        disable.reset()
        onOpenChange(state)
      }}
    >
      <DialogContent className='sm:max-w-md'>
        <form
          className='space-y-4'
          onSubmit={(e) => {
            e.preventDefault()
            if (password) disable.mutate({ body: { password } })
          }}
        >
          <DialogHeader>
            <DialogTitle>{t('Disable two-factor authentication')}</DialogTitle>
            <DialogDescription>
              {t('Enter your password to confirm.')}
            </DialogDescription>
          </DialogHeader>
          <div className='space-y-2'>
            <Label htmlFor='disable-totp-password'>{t('Password')}</Label>
            <PasswordInput
              id='disable-totp-password'
              autoComplete='current-password'
              value={password}
              onChange={(e) => setPassword(e.target.value)}
              autoFocus
            />
            {hasErrorCode(disable.error, 'invalid_password') && (
              <p className='text-sm text-destructive' role='alert'>
                {apiErrorMessage(disable.error)}
              </p>
            )}
          </div>
          <DialogFooter>
            <Button
              type='button'
              variant='outline'
              onClick={() => onOpenChange(false)}
            >
              {t('Cancel')}
            </Button>
            <Button
              type='submit'
              variant='destructive'
              disabled={!password || disable.isPending}
            >
              {disable.isPending && <Loader2 className='animate-spin' />}
              {t('Disable')}
            </Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  )
}
