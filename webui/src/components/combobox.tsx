import { useState } from 'react'
import { Check, ChevronsUpDown, X } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { cn } from '@/lib/utils'
import { Button } from '@/components/ui/button'
import {
  Command,
  CommandEmpty,
  CommandGroup,
  CommandInput,
  CommandItem,
  CommandList,
} from '@/components/ui/command'
import {
  Popover,
  PopoverContent,
  PopoverTrigger,
} from '@/components/ui/popover'

export type ComboboxOption = {
  value: string
  label: string
  /** Shown at the end of the row and searched too, e.g. a code. */
  hint?: string
  /** More words that find the option, e.g. names in other languages. */
  keywords?: string[]
}

type ComboboxProps = Omit<
  React.ComponentProps<'button'>,
  'value' | 'onChange'
> & {
  options: ComboboxOption[]
  /** The chosen value, or '' for none. */
  value: string
  onChange: (value: string) => void
  /** Texts already translated. */
  placeholder: string
  searchPlaceholder: string
  noMatchText: string
  /**
   * Lets the typed text stand as the value when no option fits, e.g. while
   * the list is unavailable. Returns the value to keep, or null to refuse it.
   */
  acceptTyped?: (typed: string) => string | null
}

/**
 * A field that opens a searchable list and keeps one choice; picking closes
 * the list. Other props (id, aria-*) go to the field, so it works inside
 * FormControl. For several choices use MultiSelect.
 */
export function Combobox({
  options,
  value,
  onChange,
  placeholder,
  searchPlaceholder,
  noMatchText,
  acceptTyped,
  disabled,
  className,
  ...props
}: ComboboxProps) {
  const { t } = useTranslation()
  const [open, setOpen] = useState(false)
  const [search, setSearch] = useState('')
  const chosen = options.find((option) => option.value === value)
  // The typed text as a value of its own, when allowed and not an option.
  const typed = acceptTyped && search.trim() ? acceptTyped(search.trim()) : null
  const offerTyped =
    typed !== null && !options.some((option) => option.value === typed)
      ? typed
      : null

  const pick = (next: string) => {
    onChange(next)
    setOpen(false)
  }
  const changeOpen = (next: boolean) => {
    setOpen(next)
    if (!next) setSearch('')
  }

  return (
    // Modal so the list scrolls with the wheel inside a dialog or sheet.
    <Popover open={open} onOpenChange={changeOpen} modal>
      <PopoverTrigger asChild>
        <Button
          type='button'
          variant='outline'
          role='combobox'
          aria-expanded={open}
          disabled={disabled}
          className={cn(
            'w-full justify-between gap-2 px-2.5 font-normal',
            className
          )}
          {...props}
        >
          {value ? (
            <span className='flex min-w-0 items-center gap-2'>
              <span className='truncate'>{chosen?.label ?? value}</span>
              {chosen?.hint && (
                <code className='font-mono text-xs text-muted-foreground'>
                  {chosen.hint}
                </code>
              )}
            </span>
          ) : (
            <span className='truncate text-muted-foreground'>
              {placeholder}
            </span>
          )}
          <ChevronsUpDown className='size-4 shrink-0 opacity-50' />
        </Button>
      </PopoverTrigger>
      <PopoverContent
        align='start'
        className='w-(--radix-popover-trigger-width) min-w-56 p-0'
      >
        <Command>
          <CommandInput
            placeholder={searchPlaceholder}
            value={search}
            onValueChange={setSearch}
          />
          <CommandList>
            {offerTyped === null ? (
              <CommandEmpty>{noMatchText}</CommandEmpty>
            ) : (
              // Outside the group: cmdk hides a group with no matching option.
              <CommandItem
                forceMount
                value={`typed:${offerTyped}`}
                onSelect={() => pick(offerTyped)}
                className='m-1'
              >
                {t('Use “{{text}}”', { text: offerTyped })}
              </CommandItem>
            )}
            <CommandGroup>
              {value && (
                <CommandItem
                  value='clear:'
                  keywords={[t('Clear')]}
                  onSelect={() => pick('')}
                  className='text-muted-foreground'
                >
                  <X />
                  {t('Clear')}
                </CommandItem>
              )}
              {options.map((option) => (
                <CommandItem
                  key={option.value}
                  value={option.value}
                  keywords={[
                    option.label,
                    option.hint,
                    ...(option.keywords ?? []),
                  ].filter(
                    (kw): kw is string =>
                      typeof kw === 'string' && kw.trim().length > 0
                  )}
                  onSelect={() => pick(option.value)}
                >
                  <Check
                    className={cn(
                      'size-4 shrink-0',
                      option.value === value ? 'opacity-100' : 'opacity-0'
                    )}
                  />
                  <span className='min-w-0 flex-1 truncate'>
                    {option.label}
                  </span>
                  {option.hint && (
                    <code className='font-mono text-xs text-muted-foreground'>
                      {option.hint}
                    </code>
                  )}
                </CommandItem>
              ))}
            </CommandGroup>
          </CommandList>
        </Command>
      </PopoverContent>
    </Popover>
  )
}
