import { z } from 'zod'
import { useForm } from 'react-hook-form'
import { zodResolver } from '@hookform/resolvers/zod'
import { useMutation, useQueryClient } from '@tanstack/react-query'
import {
  getMeQueryKey,
  updateProfileMutation,
} from '@/client/@tanstack/react-query.gen'
import type { MeOut } from '@/client/types.gen'
import i18n from '@/i18n/config'
import { Loader2 } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'
import { Button } from '@/components/ui/button'
import {
  Form,
  FormControl,
  FormDescription,
  FormField,
  FormItem,
  FormLabel,
  FormMessage,
} from '@/components/ui/form'
import { Input } from '@/components/ui/input'

// Messages are resolved lazily so they follow the current language.
const profileFormSchema = z.object({
  displayName: z
    .string()
    .trim()
    .max(64, {
      error: () =>
        i18n.t('Display name must not be longer than 64 characters.'),
    }),
})

type ProfileFormValues = z.infer<typeof profileFormSchema>

/** The signed-in user's editable profile: the display name. */
export function ProfileForm({ me }: { me: MeOut }) {
  const { t } = useTranslation()
  const queryClient = useQueryClient()

  const form = useForm<ProfileFormValues>({
    resolver: zodResolver(profileFormSchema),
    defaultValues: { displayName: me.user.displayName },
  })

  const update = useMutation({
    ...updateProfileMutation(),
    onSuccess: async (user) => {
      queryClient.setQueryData<MeOut>(getMeQueryKey(), (old) =>
        old ? { ...old, user } : old
      )
      form.reset({ displayName: user.displayName })
      toast.success(t('Profile updated.'))
    },
  })

  return (
    <Form {...form}>
      <form
        onSubmit={form.handleSubmit((body) => update.mutate({ body }))}
        className='space-y-6'
      >
        <FormItem>
          <FormLabel>{t('Email')}</FormLabel>
          <Input value={me.user.email} readOnly disabled />
          <FormDescription>
            {t(
              'Your email address is used to sign in and cannot be changed here.'
            )}
          </FormDescription>
        </FormItem>
        <FormField
          control={form.control}
          name='displayName'
          render={({ field }) => (
            <FormItem>
              <FormLabel>{t('Display name')}</FormLabel>
              <FormControl>
                <Input placeholder={me.user.email} {...field} />
              </FormControl>
              <FormDescription>
                {t(
                  'Shown in the app instead of your email. Leave empty to use your email.'
                )}
              </FormDescription>
              <FormMessage />
            </FormItem>
          )}
        />
        <Button
          type='submit'
          disabled={update.isPending || !form.formState.isDirty}
        >
          {update.isPending && <Loader2 className='animate-spin' />}
          {t('Update profile')}
        </Button>
      </form>
    </Form>
  )
}
