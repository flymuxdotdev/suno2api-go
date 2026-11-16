import { useId, type ReactNode } from 'react'
import {
  type Control,
  type FieldPath,
  type FieldValues,
  type UseFormReturn,
} from 'react-hook-form'
import { RotateCcw, Save } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { cn } from '@/lib/utils'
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
import { Switch } from '@/components/ui/switch'
import { PageActions } from '@/components/layout/section-page'

// Two columns from sm up; switch rows and groups take a whole row.
const gridClass =
  'grid min-w-0 gap-x-5 gap-y-5 sm:grid-cols-2 sm:[&>[data-settings-span=full]]:col-span-2'

type SettingsFormProps<T extends FieldValues> = {
  form: UseFormReturn<T>
  onSubmit: (values: T) => void
  /** Without `setting:update`: fields disabled, no Save. */
  readOnly: boolean
  saving: boolean
  children: ReactNode
}

/**
 * One settings section's form (as in flymux): the fields on the page, Reset
 * and Save in the page's title row.
 */
export function SettingsForm<T extends FieldValues>({
  form,
  onSubmit,
  readOnly,
  saving,
  children,
}: SettingsFormProps<T>) {
  const { t } = useTranslation()
  const id = useId()
  const unchanged = !form.formState.isDirty

  return (
    <Form {...form}>
      {!readOnly && (
        <PageActions>
          <Button
            type='button'
            variant='outline'
            size='sm'
            disabled={unchanged || saving}
            onClick={() => form.reset()}
          >
            <RotateCcw />
            {t('Reset')}
          </Button>
          <Button
            type='submit'
            form={id}
            size='sm'
            disabled={unchanged || saving}
          >
            <Save />
            {t('Save changes')}
          </Button>
        </PageActions>
      )}
      <form
        id={id}
        onSubmit={form.handleSubmit(onSubmit)}
        className='space-y-4'
      >
        {readOnly && (
          <p className='text-sm text-muted-foreground'>
            {t('You can view these settings but not change them.')}
          </p>
        )}
        <fieldset disabled={readOnly || saving} className={gridClass}>
          {children}
        </fieldset>
      </form>
    </Form>
  )
}

/**
 * Related fields under a heading, ruled off from the rest of the form.
 *
 * @public For settings sections; none uses it yet.
 */
export function SettingsGroup({
  title,
  children,
}: {
  title: ReactNode
  children: ReactNode
}) {
  // Named by its title: groups can repeat field labels (one per platform).
  const titleId = useId()
  return (
    <section
      aria-labelledby={titleId}
      data-settings-span='full'
      className='space-y-4 rounded-xl border bg-muted/20 p-4'
    >
      <h2 id={titleId} className='text-sm font-semibold'>
        {title}
      </h2>
      <div className={gridClass}>{children}</div>
    </section>
  )
}

type SwitchFieldProps<T extends FieldValues> = {
  control: Control<T>
  /** A boolean field */
  name: FieldPath<T>
  label: string
  description?: string
  /** Shown on and locked, e.g. while another setting needs it. */
  forcedOn?: boolean
}

export function SwitchField<T extends FieldValues>({
  control,
  name,
  label,
  description,
  forcedOn = false,
}: SwitchFieldProps<T>) {
  return (
    <FormField
      control={control}
      name={name}
      render={({ field }) => (
        <FormItem
          data-settings-span='full'
          className='flex flex-row items-center justify-between gap-4'
        >
          <div className='min-w-0 space-y-1'>
            <FormLabel>{label}</FormLabel>
            {description && <FormDescription>{description}</FormDescription>}
          </div>
          <FormControl>
            <Switch
              checked={field.value || forcedOn}
              onCheckedChange={field.onChange}
              disabled={forcedOn || field.disabled}
            />
          </FormControl>
        </FormItem>
      )}
    />
  )
}

type NumberFieldProps<T extends FieldValues> = {
  control: Control<T>
  /** A number field */
  name: FieldPath<T>
  label: string
  hint: string
  disabled?: boolean
  className?: string
}

/**
 * A whole-number field; an empty box is NaN, which the schema rejects.
 *
 * @public For settings sections; none uses it yet.
 */
export function NumberField<T extends FieldValues>({
  control,
  name,
  label,
  hint,
  disabled,
  className,
}: NumberFieldProps<T>) {
  return (
    <FormField
      control={control}
      name={name}
      render={({ field }) => (
        <FormItem className={cn('min-w-0', className)}>
          <FormLabel>{label}</FormLabel>
          <FormControl>
            <Input
              type='number'
              inputMode='numeric'
              {...field}
              disabled={disabled || field.disabled}
              onChange={(e) =>
                field.onChange(
                  e.target.value === '' ? Number.NaN : e.target.valueAsNumber
                )
              }
              value={Number.isNaN(field.value) ? '' : field.value}
            />
          </FormControl>
          <FormDescription>{hint}</FormDescription>
          <FormMessage />
        </FormItem>
      )}
    />
  )
}
