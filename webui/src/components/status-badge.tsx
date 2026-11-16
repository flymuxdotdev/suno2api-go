import { type ReactNode, useRef, useState } from 'react'
import { CircleAlert } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { Badge } from '@/components/ui/badge'
import {
  Popover,
  PopoverContent,
  PopoverTrigger,
} from '@/components/ui/popover'

type StatusDetailProps = {
  /** The status the detail explains; names the button for screen readers. */
  about: string
  children: ReactNode
}

/**
 * A small ⚠ that shows why a status is what it is. A mouse opens it by
 * hovering; a tap, a click or Enter opens it too and keeps it open, since
 * phones have no hover.
 *
 * @public Shared building block (see AGENTS.md); no page uses it yet.
 */
export function StatusDetail({ about, children }: StatusDetailProps) {
  const { t } = useTranslation()
  const [open, setOpen] = useState(false)
  // 'hover' closes again when the pointer leaves; 'pinned' waits for a
  // click elsewhere or Escape.
  const mode = useRef<'hover' | 'pinned' | null>(null)
  const closeTimer = useRef<number | undefined>(undefined)

  const change = (next: boolean) => {
    mode.current = next ? 'pinned' : null
    setOpen(next)
  }
  const enter = (event: React.PointerEvent) => {
    if (event.pointerType !== 'mouse') return
    window.clearTimeout(closeTimer.current)
    if (open) return
    mode.current = 'hover'
    setOpen(true)
  }
  const leave = (event: React.PointerEvent) => {
    if (event.pointerType !== 'mouse' || mode.current !== 'hover') return
    // A short delay lets the pointer cross the gap into the popover.
    closeTimer.current = window.setTimeout(() => change(false), 150)
  }

  return (
    <Popover open={open} onOpenChange={change}>
      <PopoverTrigger asChild>
        <button
          type='button'
          aria-label={t('Details: {{status}}', { status: about })}
          className='inline-flex size-5 shrink-0 items-center justify-center rounded-sm text-muted-foreground outline-none hover:text-foreground focus-visible:ring-[3px] focus-visible:ring-ring/50'
          onPointerEnter={enter}
          onPointerLeave={leave}
          onClick={(event) => {
            // A click on a popover the hover opened keeps it open.
            if (mode.current !== 'hover') return
            event.preventDefault()
            mode.current = 'pinned'
          }}
        >
          <CircleAlert className='size-3.5' />
        </button>
      </PopoverTrigger>
      <PopoverContent
        side='top'
        className='w-auto max-w-xs p-3 text-sm break-words'
        onPointerEnter={enter}
        onPointerLeave={leave}
        onOpenAutoFocus={(event) => event.preventDefault()}
      >
        {children}
      </PopoverContent>
    </Popover>
  )
}

type StatusBadgeProps = {
  label: string
  /** Tone classes, e.g. from the feature's state-to-class map. */
  className?: string
  /** Why the status is what it is; adds a ⚠ that shows it. */
  detail?: ReactNode
}

/** A status badge, with its details behind a ⚠ instead of inline text. */
export function StatusBadge({ label, className, detail }: StatusBadgeProps) {
  return (
    <span className='inline-flex items-center gap-1'>
      <Badge variant='outline' className={className}>
        {label}
      </Badge>
      {detail && <StatusDetail about={label}>{detail}</StatusDetail>}
    </span>
  )
}
