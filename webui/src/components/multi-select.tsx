import { useState } from 'react'
import { Check, ChevronsUpDown } from 'lucide-react'
import { cn } from '@/lib/utils'
import { Badge } from '@/components/ui/badge'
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

export type MultiSelectOption = {
  value: string
  label: string
  /** Shown at the end of the row and searched too, e.g. a code. */
  hint?: string
  /** A badge after the label, e.g. "Super". */
  badge?: string
}

type MultiSelectProps = Omit<
  React.ComponentProps<'button'>,
  'value' | 'onChange'
> & {
  options: MultiSelectOption[]
  value: string[]
  onChange: (value: string[]) => void
  /** Texts already translated. */
  placeholder: string
  /** Shown, disabled, when there is nothing to choose. */
  emptyText: string
  searchPlaceholder: string
  noMatchText: string
}

/**
 * A field showing the chosen options that opens a searchable list, where each
 * click adds or removes one and the list stays open for picking several.
 * Other props (id, aria-*) go to the field, so it works inside FormControl.
 */
export function MultiSelect({
  options,
  value,
  onChange,
  placeholder,
  emptyText,
  searchPlaceholder,
  noMatchText,
  disabled,
  className,
  ...props
}: MultiSelectProps) {
  const [open, setOpen] = useState(false)
  const chosen = options.filter((option) => value.includes(option.value))

  const toggle = (next: string) =>
    onChange(
      value.includes(next) ? value.filter((v) => v !== next) : [...value, next]
    )

  return (
    // Modal so the list scrolls with the wheel inside a dialog.
    <Popover open={open} onOpenChange={setOpen} modal>
      <PopoverTrigger asChild>
        <Button
          type='button'
          variant='outline'
          role='combobox'
          aria-expanded={open}
          disabled={disabled || options.length === 0}
          className={cn(
            'h-auto min-h-8 w-full justify-between gap-2 px-2.5 py-1 font-normal',
            className
          )}
          {...props}
        >
          {chosen.length > 0 ? (
            <span className='flex min-w-0 flex-wrap gap-1'>
              {chosen.map((option) => (
                <Badge
                  key={option.value}
                  variant='secondary'
                  className='rounded-full'
                >
                  {option.label}
                </Badge>
              ))}
            </span>
          ) : (
            <span className='text-muted-foreground'>
              {options.length ? placeholder : emptyText}
            </span>
          )}
          <ChevronsUpDown className='size-4 shrink-0 opacity-50' />
        </Button>
      </PopoverTrigger>
      <PopoverContent
        align='start'
        className='w-(--radix-popover-trigger-width) p-0'
      >
        <Command>
          <CommandInput placeholder={searchPlaceholder} />
          <CommandList>
            <CommandEmpty>{noMatchText}</CommandEmpty>
            <CommandGroup>
              {options.map((option) => {
                const on = value.includes(option.value)
                return (
                  <CommandItem
                    key={option.value}
                    // Searched by label and hint.
                    value={`${option.label} ${option.hint ?? ''}`}
                    aria-checked={on}
                    onSelect={() => toggle(option.value)}
                  >
                    <span
                      aria-hidden='true'
                      className={cn(
                        'flex size-4 shrink-0 items-center justify-center rounded-[4px] border border-input',
                        on &&
                          'border-primary bg-primary text-primary-foreground'
                      )}
                    >
                      {on && <Check className='size-3.5 text-current' />}
                    </span>
                    <span className='min-w-0 flex-1 truncate'>
                      {option.label}
                    </span>
                    {option.badge && (
                      <Badge className='rounded-full'>{option.badge}</Badge>
                    )}
                    {option.hint && (
                      <code className='font-mono text-xs text-muted-foreground'>
                        {option.hint}
                      </code>
                    )}
                  </CommandItem>
                )
              })}
            </CommandGroup>
          </CommandList>
        </Command>
      </PopoverContent>
    </Popover>
  )
}
