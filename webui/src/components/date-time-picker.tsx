import { useId, useState } from 'react'
import { format, isValid, parse } from 'date-fns'
import { dateLocale } from '@/i18n/languages'
import { CalendarIcon, X } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { useFormatDateTime } from '@/lib/format'
import { cn } from '@/lib/utils'
import { Button } from '@/components/ui/button'
import { Calendar } from '@/components/ui/calendar'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import {
  Popover,
  PopoverContent,
  PopoverTrigger,
} from '@/components/ui/popover'

// The value keeps the datetime-local format, so forms convert it as before.
const VALUE_FORMAT = "yyyy-MM-dd'T'HH:mm"

type DateTimePickerProps = Omit<
  React.ComponentProps<'button'>,
  'value' | 'onChange'
> & {
  /** Local "YYYY-MM-DDTHH:mm", or '' for none. */
  value: string
  onChange: (value: string) => void
  /** Shown when there is no value; already translated. */
  placeholder: string
}

/**
 * A field that opens a calendar with a time below it. Clearing sets ''.
 * Other props (id, aria-*) go to the field, so it works inside FormControl.
 */
export function DateTimePicker({
  value,
  onChange,
  placeholder,
  disabled,
  className,
  ...props
}: DateTimePickerProps) {
  const { t, i18n } = useTranslation()
  const formatDateTime = useFormatDateTime()
  const timeId = useId()
  const [open, setOpen] = useState(false)
  const parsed = value ? parse(value, VALUE_FORMAT, new Date()) : undefined
  const date = parsed && isValid(parsed) ? parsed : undefined
  const time = date ? format(date, 'HH:mm') : ''

  const setDay = (day: Date | undefined) => {
    if (!day) return
    // A first pick keeps the current time of day.
    const hhmm = time || format(new Date(), 'HH:mm')
    onChange(`${format(day, 'yyyy-MM-dd')}T${hhmm}`)
  }
  const setTime = (hhmm: string) => {
    if (!/^\d{2}:\d{2}$/.test(hhmm)) return
    onChange(`${format(date ?? new Date(), 'yyyy-MM-dd')}T${hhmm}`)
  }

  return (
    // Modal so it works inside a dialog or sheet.
    <Popover open={open} onOpenChange={setOpen} modal>
      <PopoverTrigger asChild>
        <Button
          type='button'
          variant='outline'
          disabled={disabled}
          className={cn(
            'w-full justify-between gap-2 px-2.5 font-normal',
            className
          )}
          {...props}
        >
          {date ? (
            <span className='truncate'>
              {formatDateTime(date.toISOString())}
            </span>
          ) : (
            <span className='truncate text-muted-foreground'>
              {placeholder}
            </span>
          )}
          <CalendarIcon className='size-4 shrink-0 opacity-50' />
        </Button>
      </PopoverTrigger>
      <PopoverContent align='start' className='w-auto p-0'>
        <Calendar
          mode='single'
          selected={date}
          defaultMonth={date}
          onSelect={setDay}
          locale={dateLocale(i18n.resolvedLanguage)}
        />
        <div className='flex items-center gap-2 border-t p-3'>
          <Label htmlFor={timeId}>{t('Time')}</Label>
          <Input
            id={timeId}
            type='time'
            value={time}
            onChange={(event) => setTime(event.target.value)}
            className='w-28 [&::-webkit-calendar-picker-indicator]:hidden'
          />
          {value && (
            <Button
              type='button'
              variant='ghost'
              size='sm'
              className='ms-auto'
              onClick={() => {
                onChange('')
                setOpen(false)
              }}
            >
              <X />
              {t('Clear')}
            </Button>
          )}
        </div>
      </PopoverContent>
    </Popover>
  )
}
