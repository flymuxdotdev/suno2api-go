import { useEffect, useRef, type ComponentProps } from 'react'
import { Search } from 'lucide-react'
import { cn } from '@/lib/utils'
import { Input } from '@/components/ui/input'

type SearchInputProps = Omit<ComponentProps<typeof Input>, 'onChange'> & {
  value: string
  onChange: (value: string) => void
}

/**
 * The list pages' search box: a search icon, a "/" hint, "/" to jump to it
 * from anywhere on the page (unless typing elsewhere) and Escape to clear.
 */
export function SearchInput({
  value,
  onChange,
  className,
  ...props
}: SearchInputProps) {
  const ref = useRef<HTMLInputElement>(null)

  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if (e.key !== '/' || e.metaKey || e.ctrlKey || e.altKey) return
      const target = e.target
      if (
        target instanceof Element &&
        target.closest(
          'input, textarea, select, [contenteditable=true], [role=dialog]'
        )
      )
        return
      e.preventDefault()
      ref.current?.focus()
    }
    window.addEventListener('keydown', onKey)
    return () => window.removeEventListener('keydown', onKey)
  }, [])

  return (
    <div className={cn('relative w-full sm:w-64', className)}>
      <Search className='pointer-events-none absolute start-2.5 top-1/2 size-4 -translate-y-1/2 text-muted-foreground' />
      <Input
        ref={ref}
        type='search'
        value={value}
        onChange={(e) => onChange(e.target.value)}
        onKeyDown={(e) => {
          if (e.key === 'Escape' && value) {
            e.preventDefault()
            onChange('')
          }
        }}
        aria-keyshortcuts='/'
        className='h-8 ps-8 pe-8 [&::-webkit-search-cancel-button]:hidden'
        {...props}
      />
      <kbd className='pointer-events-none absolute end-2 top-1/2 -translate-y-1/2 rounded border bg-muted px-1.5 font-mono text-[10px] text-muted-foreground'>
        /
      </kbd>
    </div>
  )
}
