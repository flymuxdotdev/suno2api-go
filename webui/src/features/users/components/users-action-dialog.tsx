import { z } from 'zod'
import { useForm } from 'react-hook-form'
import { zodResolver } from '@hookform/resolvers/zod'
import { useMutation } from '@tanstack/react-query'
import {
  createUserMutation,
  updateUserMutation,
} from '@/client/@tanstack/react-query.gen'
import { type AdminUser } from '@/client/types.gen'
import i18n from '@/i18n/config'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'
import { apiErrorMessage, hasErrorCode, isUnauthorized } from '@/lib/api-error'
import { useMe } from '@/lib/session'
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
import { Input } from '@/components/ui/input'
import { MultiSelect } from '@/components/multi-select'
import { PasswordInput } from '@/components/password-input'
import { SelectDropdown } from '@/components/select-dropdown'
import { useAssignableRoles, useInvalidateUsers } from '../api'
import { statuses } from '../data/data'

const PASSWORD_MIN = 8
const PASSWORD_MAX = 128

// Messages are resolved lazily so they follow the current language. Email
// and password are required when creating; when editing, the email is
// read-only and an empty password means "keep the current one".
const formSchema = z
  .object({
    isEdit: z.boolean(),
    email: z.string().trim(),
    displayName: z
      .string()
      .trim()
      .max(64, {
        error: () => i18n.t('Display name must be at most 64 characters.'),
      }),
    password: z.string(),
    status: z.enum(['active', 'disabled']),
    roleIds: z.array(z.string()),
  })
  .superRefine((data, ctx) => {
    if (!data.isEdit) {
      if (!data.email) {
        ctx.addIssue({
          code: 'custom',
          path: ['email'],
          message: i18n.t('Email is required.'),
        })
      } else if (!z.email().safeParse(data.email).success) {
        ctx.addIssue({
          code: 'custom',
          path: ['email'],
          message: i18n.t('Please enter a valid email address.'),
        })
      }
      if (!data.password) {
        ctx.addIssue({
          code: 'custom',
          path: ['password'],
          message: i18n.t('Password is required.'),
        })
        return
      }
    }
    if (
      data.password &&
      (data.password.length < PASSWORD_MIN ||
        data.password.length > PASSWORD_MAX)
    ) {
      ctx.addIssue({
        code: 'custom',
        path: ['password'],
        message: i18n.t(
          'Password must be between {{min}} and {{max}} characters.',
          { min: PASSWORD_MIN, max: PASSWORD_MAX }
        ),
      })
    }
  })
type UserForm = z.infer<typeof formSchema>

type UserActionDialogProps = {
  /** The user to edit; omitted to create a new one. */
  currentRow?: AdminUser
  open: boolean
  onOpenChange: (open: boolean) => void
}

export function UsersActionDialog({
  currentRow,
  open,
  onOpenChange,
}: UserActionDialogProps) {
  const { t } = useTranslation()
  const isEdit = !!currentRow
  const { data: me } = useMe()
  // One's own password is changed from the profile, with the current one.
  const isSelf = isEdit && currentRow?.id === me?.user.id
  const { canReadRoles, roles } = useAssignableRoles()
  const invalidateUsers = useInvalidateUsers()

  const form = useForm<UserForm>({
    resolver: zodResolver(formSchema),
    defaultValues: {
      isEdit,
      email: currentRow?.email ?? '',
      displayName: currentRow?.displayName ?? '',
      password: '',
      status: currentRow?.status ?? 'active',
      roleIds: currentRow?.roles.map((r) => r.id) ?? [],
    },
  })

  const close = () => {
    form.reset()
    onOpenChange(false)
  }

  const onError = (error: unknown) => {
    if (isUnauthorized(error)) return // main.tsx sends the user to sign-in
    if (hasErrorCode(error, 'email_taken')) {
      form.setError('email', { message: apiErrorMessage(error) })
      return
    }
    toast.error(apiErrorMessage(error))
  }

  const onSuccess = async (message: string) => {
    toast.success(message)
    close()
    await invalidateUsers()
  }

  const create = useMutation({
    ...createUserMutation(),
    onError,
    onSuccess: (user) =>
      onSuccess(t('User {{email}} created.', { email: user.email })),
  })
  const update = useMutation({
    ...updateUserMutation(),
    onError,
    onSuccess: (user) =>
      onSuccess(t('User {{email}} updated.', { email: user.email })),
  })
  const isPending = create.isPending || update.isPending

  const onSubmit = (values: UserForm) => {
    // Without role:read the roles are unknown here, so leave them untouched.
    const roleIds = canReadRoles ? values.roleIds : undefined
    if (currentRow) {
      update.mutate({
        path: { id: currentRow.id },
        body: {
          displayName: values.displayName,
          status: values.status,
          roleIds,
          ...(values.password ? { password: values.password } : {}),
        },
      })
    } else {
      create.mutate({
        body: {
          email: values.email,
          password: values.password,
          status: values.status,
          roleIds,
          ...(values.displayName ? { displayName: values.displayName } : {}),
        },
      })
    }
  }

  return (
    <Dialog
      open={open}
      onOpenChange={(state) => {
        if (!state) close()
      }}
    >
      <DialogContent className='sm:max-w-lg'>
        <DialogHeader className='text-start'>
          <DialogTitle>{isEdit ? t('Edit User') : t('Add User')}</DialogTitle>
          <DialogDescription>
            {isEdit
              ? t('Update the user here.')
              : t('Create a new user account.')}{' '}
            {t("Click save when you're done.")}
          </DialogDescription>
        </DialogHeader>
        <div className='max-h-[65vh] w-[calc(100%+0.75rem)] overflow-y-auto py-1 pe-3'>
          <Form {...form}>
            <form
              id='user-form'
              onSubmit={form.handleSubmit(onSubmit)}
              className='space-y-4 px-0.5'
            >
              <FormField
                control={form.control}
                name='email'
                render={({ field }) => (
                  <FormItem>
                    <FormLabel>{t('Email')}</FormLabel>
                    <FormControl>
                      <Input
                        type='email'
                        placeholder='name@example.com'
                        autoComplete='off'
                        {...field}
                        readOnly={isEdit}
                        disabled={isEdit}
                      />
                    </FormControl>
                    <FormMessage />
                  </FormItem>
                )}
              />
              <FormField
                control={form.control}
                name='displayName'
                render={({ field }) => (
                  <FormItem>
                    <FormLabel>{t('Display Name')}</FormLabel>
                    <FormControl>
                      <Input autoComplete='off' {...field} />
                    </FormControl>
                    <FormMessage />
                  </FormItem>
                )}
              />
              {!isSelf && (
                <FormField
                  control={form.control}
                  name='password'
                  render={({ field }) => (
                    <FormItem>
                      <FormLabel>
                        {isEdit ? t('New Password') : t('Password')}
                      </FormLabel>
                      <FormControl>
                        <PasswordInput autoComplete='new-password' {...field} />
                      </FormControl>
                      {isEdit && (
                        <FormDescription>
                          {t('Leave empty to keep the current password.')}
                        </FormDescription>
                      )}
                      <FormMessage />
                    </FormItem>
                  )}
                />
              )}
              <FormField
                control={form.control}
                name='status'
                render={({ field }) => (
                  <FormItem>
                    <FormLabel>{t('Status')}</FormLabel>
                    <SelectDropdown
                      className='w-full'
                      defaultValue={field.value}
                      onValueChange={field.onChange}
                      items={statuses.map(({ label, value }) => ({
                        label: t(label),
                        value,
                      }))}
                    />
                    <FormMessage />
                  </FormItem>
                )}
              />
              {canReadRoles && (
                <FormField
                  control={form.control}
                  name='roleIds'
                  render={({ field }) => (
                    <FormItem>
                      <FormLabel>{t('Roles')}</FormLabel>
                      <FormControl>
                        <MultiSelect
                          options={roles.map((role) => ({
                            value: role.id,
                            label: role.name,
                            hint: role.code,
                            badge: role.isSuper ? t('Super') : undefined,
                          }))}
                          value={field.value}
                          onChange={field.onChange}
                          disabled={isPending}
                          placeholder={t('Select roles')}
                          emptyText={t('No roles defined.')}
                          searchPlaceholder={t('Search roles...')}
                          noMatchText={t('No roles match.')}
                        />
                      </FormControl>
                      <FormMessage />
                    </FormItem>
                  )}
                />
              )}
            </form>
          </Form>
        </div>
        <DialogFooter>
          <Button
            type='button'
            variant='outline'
            onClick={close}
            disabled={isPending}
          >
            {t('Cancel')}
          </Button>
          <Button type='submit' form='user-form' disabled={isPending}>
            {t('Save changes')}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  )
}
