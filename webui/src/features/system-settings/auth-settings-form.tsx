import { useForm } from 'react-hook-form'
import { useMutation, useQueryClient } from '@tanstack/react-query'
import {
  getAuthConfigQueryKey,
  getSystemSettingsQueryKey,
  updateAuthSettingsMutation,
} from '@/client/@tanstack/react-query.gen'
import type { AuthSettings } from '@/client/types.gen'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'
import { SettingsForm, SwitchField } from './settings-form'

type AuthSettingsValues = Required<AuthSettings>

type AuthSettingsFormProps = {
  settings: AuthSettingsValues
  /** Without `setting:update` the switches are shown but disabled. */
  readOnly: boolean
}

export function AuthSettingsForm({
  settings,
  readOnly,
}: AuthSettingsFormProps) {
  const { t } = useTranslation()
  const queryClient = useQueryClient()
  const form = useForm<AuthSettingsValues>({ values: settings })

  // No onError: the global handler toasts the translated error.
  const save = useMutation({
    ...updateAuthSettingsMutation(),
    onSuccess: async () => {
      await Promise.all([
        queryClient.invalidateQueries({
          queryKey: getSystemSettingsQueryKey(),
        }),
        // The public flags read by the sign-in and sign-up pages.
        queryClient.invalidateQueries({ queryKey: getAuthConfigQueryKey() }),
      ])
      toast.success(t('Settings saved'))
    },
  })

  return (
    <SettingsForm
      form={form}
      onSubmit={(values) => save.mutate({ body: values })}
      readOnly={readOnly}
      saving={save.isPending}
    >
      <SwitchField
        control={form.control}
        name='registrationEnabled'
        label={t('Allow registration')}
        description={t(
          'Visitors can create their own accounts on the sign-up page.'
        )}
      />
      <SwitchField
        control={form.control}
        name='emailVerificationRequired'
        label={t('Require email verification')}
        description={t(
          'New accounts must confirm their email address before they can sign in.'
        )}
      />
    </SettingsForm>
  )
}
