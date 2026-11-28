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

// Two columns from sm up; switch rows and groups take a whole row.
const gridClass =
  'grid min-w-0 gap-x-5 gap-y-5 sm:grid-cols-2 sm:[&>[data-settings-span=full]]:col-span-2'

type SettingsFormProps<T extends FieldValues> = {
  form: UseFormReturn<T>
  onSubmit: (values: T) => void
  /** Without `setting:update`: fields disabled, no Save. */
  readOnly: boolean
  saving: boolean
  extraActions?: ReactNode
  children: ReactNode
}

/**
 * One settings section's form: its fields, then its own Reset and Save, so
 * several sections can share the page.
 */
export function SettingsForm<T extends FieldValues>({
  form,
  onSubmit,
  readOnly,
  saving,
  extraActions,
  children,
}: SettingsFormProps<T>) {
  const { t } = useTranslation()
  const id = useId()
  const unchanged = !form.formState.isDirty

  return (
    <Form {...form}>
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
        {!readOnly && (
          <div className='flex flex-wrap items-center justify-between gap-2 border-t pt-4'>
            <div className='flex items-center gap-2'>{extraActions}</div>
            <div className='flex items-center gap-2'>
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
              <Button type='submit' size='sm' disabled={unchanged || saving}>
                <Save />
                {t('Save changes')}
              </Button>
            </div>
          </div>
        )}
      </form>
    </Form>
  )
}

/** Related fields under a heading, ruled off from the rest of the form. */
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
  /** Locked as it is, e.g. until another setting is on. */
  disabled?: boolean
}

export function SwitchField<T extends FieldValues>({
  control,
  name,
  label,
  description,
  forcedOn = false,
  disabled = false,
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
              disabled={forcedOn || disabled || field.disabled}
            />
          </FormControl>
        </FormItem>
      )}
    />
  )
}

type TextFieldProps<T extends FieldValues> = {
  control: Control<T>
  /** A string field */
  name: FieldPath<T>
  label: string
  hint?: ReactNode
  placeholder?: string
  /** Codes, URLs and IDs read better in a monospace font. */
  mono?: boolean
  /** Take the whole row. */
  full?: boolean
  /** Shown after the box, e.g. a button acting on its value. */
  addon?: ReactNode
}

export function TextField<T extends FieldValues>({
  control,
  name,
  label,
  hint,
  placeholder,
  mono = false,
  full = false,
  addon,
}: TextFieldProps<T>) {
  return (
    <FormField
      control={control}
      name={name}
      render={({ field }) => (
        <FormItem
          className='min-w-0'
          data-settings-span={full ? 'full' : undefined}
        >
          <FormLabel>{label}</FormLabel>
          <div className='flex gap-2'>
            <FormControl>
              <Input
                {...field}
                placeholder={placeholder}
                autoComplete='off'
                spellCheck={false}
                className={cn(mono && 'font-mono text-xs md:text-xs')}
              />
            </FormControl>
            {addon}
          </div>
          {hint && <FormDescription>{hint}</FormDescription>}
          <FormMessage />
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
