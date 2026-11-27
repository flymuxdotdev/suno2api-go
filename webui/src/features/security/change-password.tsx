import { useState } from 'react'
import { z } from 'zod'
import { useForm } from 'react-hook-form'
import { zodResolver } from '@hookform/resolvers/zod'
import { useMutation, useQueryClient } from '@tanstack/react-query'
import {
  changePasswordMutation,
  listAdminApiKeysQueryKey,
} from '@/client/@tanstack/react-query.gen'
import i18n from '@/i18n/config'
import { KeyRound, Loader2 } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'
import { apiErrorMessage, hasErrorCode } from '@/lib/api-error'
import { handleServerError } from '@/lib/handle-server-error'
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
  Form,
  FormControl,
  FormDescription,
  FormField,
  FormItem,
  FormLabel,
  FormMessage,
} from '@/components/ui/form'
import { PasswordInput } from '@/components/password-input'
import { TitledCard } from '@/components/titled-card'
import { passwordSchema } from '@/features/auth/password'

// Messages are resolved lazily so they follow the current language.
const passwordFormSchema = z
  .object({
    currentPassword: z
      .string()
      .min(1, { error: () => i18n.t('Please enter your current password.') }),
    newPassword: passwordSchema(),
    confirmPassword: z
      .string()
      .min(1, { error: () => i18n.t('Please confirm your password.') }),
  })
  .refine((data) => data.newPassword === data.confirmPassword, {
    error: () => i18n.t("Passwords don't match."),
    path: ['confirmPassword'],
  })

type PasswordFormValues = z.infer<typeof passwordFormSchema>

const EMPTY = { currentPassword: '', newPassword: '', confirmPassword: '' }

/** The password row of the profile page; the form opens in a dialog. */
export function PasswordCard() {
  const { t } = useTranslation()
  const [open, setOpen] = useState(false)
  return (
    <>
      <TitledCard
        icon={<KeyRound />}
        title={t('Password')}
        description={t(
          'Change your password. Other devices signed in to your account will be signed out.'
        )}
        action={
          <Button variant='outline' size='sm' onClick={() => setOpen(true)}>
            {t('Change password')}
          </Button>
        }
      />
      <ChangePasswordDialog open={open} onOpenChange={setOpen} />
    </>
  )
}

function ChangePasswordDialog({
  open,
  onOpenChange,
}: {
  open: boolean
  onOpenChange: (open: boolean) => void
}) {
  const { t } = useTranslation()
  const queryClient = useQueryClient()
  const form = useForm<PasswordFormValues>({
    resolver: zodResolver(passwordFormSchema),
    defaultValues: EMPTY,
  })

  // Closing discards what was typed; passwords should not linger.
  const close = () => {
    form.reset(EMPTY)
    onOpenChange(false)
  }

  const change = useMutation({
    ...changePasswordMutation(),
    onSuccess: () => {
      close()
      // The server also revokes every personal admin API key.
      void queryClient.invalidateQueries({
        queryKey: listAdminApiKeysQueryKey(),
      })
      toast.success(
        t(
          'Password changed. Your other sessions have been signed out and your admin API keys revoked.'
        )
      )
    },
    onError: (error) => {
      if (hasErrorCode(error, 'invalid_password')) {
        form.setError('currentPassword', { message: apiErrorMessage(error) })
        return
      }
      handleServerError(error)
    },
  })

  return (
    <Dialog
      open={open}
      onOpenChange={(state) => (state ? onOpenChange(true) : close())}
    >
      <DialogContent className='sm:max-w-md'>
        <Form {...form}>
          <form
            onSubmit={form.handleSubmit(({ currentPassword, newPassword }) =>
              change.mutate({ body: { currentPassword, newPassword } })
            )}
            className='space-y-4'
          >
            <DialogHeader>
              <DialogTitle>{t('Change password')}</DialogTitle>
              <DialogDescription>
                {t(
                  'Change your password. Other devices signed in to your account will be signed out.'
                )}
              </DialogDescription>
            </DialogHeader>
            <FormField
              control={form.control}
              name='currentPassword'
              render={({ field }) => (
                <FormItem>
                  <FormLabel>{t('Current password')}</FormLabel>
                  <FormControl>
                    <PasswordInput
                      autoComplete='current-password'
                      autoFocus
                      {...field}
                    />
                  </FormControl>
                  <FormMessage />
                </FormItem>
              )}
            />
            <FormField
              control={form.control}
              name='newPassword'
              render={({ field }) => (
                <FormItem>
                  <FormLabel>{t('New password')}</FormLabel>
                  <FormControl>
                    <PasswordInput autoComplete='new-password' {...field} />
                  </FormControl>
                  <FormDescription>{t('8 to 128 characters.')}</FormDescription>
                  <FormMessage />
                </FormItem>
              )}
            />
            <FormField
              control={form.control}
              name='confirmPassword'
              render={({ field }) => (
                <FormItem>
                  <FormLabel>{t('Confirm Password')}</FormLabel>
                  <FormControl>
                    <PasswordInput autoComplete='new-password' {...field} />
                  </FormControl>
                  <FormMessage />
                </FormItem>
              )}
            />
            <DialogFooter>
              <Button type='button' variant='outline' onClick={close}>
                {t('Cancel')}
              </Button>
              <Button type='submit' disabled={change.isPending}>
                {change.isPending && <Loader2 className='animate-spin' />}
                {t('Change password')}
              </Button>
            </DialogFooter>
          </form>
        </Form>
      </DialogContent>
    </Dialog>
  )
}
