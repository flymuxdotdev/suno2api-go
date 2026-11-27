import { useMemo } from 'react'
import { z } from 'zod'
import { useForm } from 'react-hook-form'
import { zodResolver } from '@hookform/resolvers/zod'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import {
  createRoleMutation,
  listPermissionsOptions,
  listRolesQueryKey,
  updateRoleMutation,
} from '@/client/@tanstack/react-query.gen'
import type { Role } from '@/client/types.gen'
import i18n from '@/i18n/config'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'
import { apiErrorMessage, hasErrorCode, isUnauthorized } from '@/lib/api-error'
import { handleServerError } from '@/lib/handle-server-error'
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
import {
  Sheet,
  SheetContent,
  SheetDescription,
  SheetFooter,
  SheetHeader,
  SheetTitle,
} from '@/components/ui/sheet'
import { Textarea } from '@/components/ui/textarea'
import { useInvalidateUsers } from '@/features/users/api'
import { groupPermissions } from './permission-labels'
import { PermissionPicker } from './permission-picker'

// Same rule as the backend's RoleCreate.code.
const CODE_PATTERN = /^[a-z][a-z0-9_]{1,63}$/

// Messages are resolved lazily so they follow the current language.
const formSchema = z.object({
  code: z.string().regex(CODE_PATTERN, {
    error: () =>
      i18n.t(
        'Use 2–64 lowercase letters, digits or underscores, starting with a letter.'
      ),
  }),
  name: z
    .string()
    .trim()
    .min(1, { error: () => i18n.t('Please enter a name.') })
    .max(64, {
      error: () => i18n.t('The name must not be longer than 64 characters.'),
    }),
  description: z.string().max(500, {
    error: () =>
      i18n.t('The description must not be longer than 500 characters.'),
  }),
  permissions: z.array(z.string()),
})

type RoleForm = z.infer<typeof formSchema>

export type RoleSheetMode = 'create' | 'edit' | 'view'

type RoleSheetProps = {
  open: boolean
  onOpenChange: (open: boolean) => void
  mode: RoleSheetMode
  /** Required for edit and view. */
  role?: Role
}

/**
 * Create, edit or view a role in a drawer from the right. The drawer takes
 * the full window height, so a long permission list still fits.
 */
export function RoleSheet({ open, onOpenChange, mode, role }: RoleSheetProps) {
  const { t } = useTranslation()
  const queryClient = useQueryClient()
  // The super role passes every check; its permissions are not editable.
  const readOnly = mode === 'view' || !!role?.isSuper
  const isCreate = mode === 'create'

  const permissionsQuery = useQuery({
    ...listPermissionsOptions(),
    enabled: open,
    staleTime: 5 * 60 * 1000,
  })
  const groups = useMemo(
    () => groupPermissions(permissionsQuery.data?.permissions ?? []),
    [permissionsQuery.data]
  )

  const invalidateUsers = useInvalidateUsers()
  const form = useForm<RoleForm>({
    resolver: zodResolver(formSchema),
    defaultValues: {
      code: role?.code ?? '',
      name: role?.name ?? '',
      description: role?.description ?? '',
      permissions: role?.permissions ?? [],
    },
  })

  const onSuccess = async (message: string) => {
    // Users' role badges and the caller's own permissions follow the role.
    await Promise.all([
      queryClient.invalidateQueries({ queryKey: listRolesQueryKey() }),
      invalidateUsers(),
    ])
    toast.success(message)
    onOpenChange(false)
  }

  const onError = (error: unknown) => {
    if (hasErrorCode(error, 'role_code_taken')) {
      form.setError('code', { message: apiErrorMessage(error) })
    } else if (!isUnauthorized(error)) {
      handleServerError(error)
    }
  }

  const createRole = useMutation({
    ...createRoleMutation(),
    onSuccess: () => onSuccess(t('Role created')),
    onError,
  })
  const updateRole = useMutation({
    ...updateRoleMutation(),
    onSuccess: () => onSuccess(t('Role updated')),
    onError,
  })
  const isPending = createRole.isPending || updateRole.isPending

  const onSubmit = (values: RoleForm) => {
    if (readOnly) return
    const body = {
      name: values.name,
      description: values.description,
      permissions: values.permissions,
    }
    if (isCreate) {
      createRole.mutate({ body: { code: values.code, ...body } })
    } else if (role) {
      updateRole.mutate({ path: { id: role.id }, body })
    }
  }

  const title = isCreate
    ? t('Create role')
    : readOnly
      ? t('Role details')
      : t('Edit role')

  return (
    <Sheet open={open} onOpenChange={onOpenChange}>
      <SheetContent className='w-full gap-0 sm:max-w-xl'>
        <SheetHeader className='border-b px-6 py-4 text-start'>
          <SheetTitle>{title}</SheetTitle>
          <SheetDescription>
            {role?.isSuper
              ? t(
                  'The super administrator role always has every permission and cannot be changed.'
                )
              : t('A role grants its users the permissions selected below.')}
          </SheetDescription>
        </SheetHeader>
        <Form {...form}>
          <form
            id='role-form'
            onSubmit={form.handleSubmit(onSubmit)}
            className='min-h-0 flex-1 space-y-4 overflow-y-auto px-6 py-4'
          >
            <FormField
              control={form.control}
              name='code'
              render={({ field }) => (
                <FormItem>
                  <FormLabel>{t('Code')}</FormLabel>
                  <FormControl>
                    <Input
                      placeholder='support_agent'
                      autoComplete='off'
                      className='font-mono'
                      disabled={!isCreate}
                      {...field}
                    />
                  </FormControl>
                  {isCreate && (
                    <FormDescription>
                      {t('Used by the system; cannot be changed later.')}
                    </FormDescription>
                  )}
                  <FormMessage />
                </FormItem>
              )}
            />
            <FormField
              control={form.control}
              name='name'
              render={({ field }) => (
                <FormItem>
                  <FormLabel>{t('Role name')}</FormLabel>
                  <FormControl>
                    <Input
                      placeholder={t('Support agent')}
                      autoComplete='off'
                      disabled={readOnly}
                      {...field}
                    />
                  </FormControl>
                  <FormMessage />
                </FormItem>
              )}
            />
            <FormField
              control={form.control}
              name='description'
              render={({ field }) => (
                <FormItem>
                  <FormLabel>{t('Description')}</FormLabel>
                  <FormControl>
                    <Textarea
                      className='resize-none'
                      rows={2}
                      disabled={readOnly}
                      {...field}
                    />
                  </FormControl>
                  <FormMessage />
                </FormItem>
              )}
            />
            <FormField
              control={form.control}
              name='permissions'
              render={({ field }) => {
                const known = groups.flatMap((g) => g.permissions)
                const chosen = role?.isSuper
                  ? known.length
                  : known.filter((p) => field.value.includes(p.code)).length
                return (
                  <FormItem>
                    <div className='flex items-center justify-between gap-2'>
                      <FormLabel>{t('Permissions')}</FormLabel>
                      {!permissionsQuery.isPending && (
                        <span className='text-xs text-muted-foreground tabular-nums'>
                          {t('Selected {{count}} / {{total}}', {
                            count: chosen,
                            total: known.length,
                          })}
                        </span>
                      )}
                    </div>
                    {permissionsQuery.isPending ? (
                      <p className='text-sm text-muted-foreground'>
                        {t('Loading...')}
                      </p>
                    ) : (
                      <PermissionPicker
                        groups={groups}
                        value={field.value}
                        onChange={field.onChange}
                        allChecked={role?.isSuper}
                        disabled={readOnly}
                      />
                    )}
                    <FormMessage />
                  </FormItem>
                )
              }}
            />
          </form>
        </Form>
        <SheetFooter className='flex-row justify-end border-t px-6 py-4'>
          <Button variant='outline' onClick={() => onOpenChange(false)}>
            {readOnly ? t('Close') : t('Cancel')}
          </Button>
          {!readOnly && (
            <Button type='submit' form='role-form' disabled={isPending}>
              {isCreate ? t('Create role') : t('Save changes')}
            </Button>
          )}
        </SheetFooter>
      </SheetContent>
    </Sheet>
  )
}
