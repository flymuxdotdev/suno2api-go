import { createContext, useContext, useState, type ReactNode } from 'react'
import { createPortal } from 'react-dom'
import { cn } from '@/lib/utils'
import { Main } from './main'

const FooterSlot = createContext<HTMLElement | null>(null)
const ActionsSlot = createContext<HTMLElement | null>(null)

type SectionPageProps = {
  title: ReactNode
  /** Buttons at the end of the title row, e.g. "Add user". */
  actions?: ReactNode
  children: ReactNode
  /**
   * Fill the window: the body takes the remaining height and scrolls inside,
   * with the footer pinned below it. For list pages.
   */
  fixed?: boolean
}

/**
 * The console page frame (as in flymux): a compact title row with actions,
 * the body, and a footer bar with a rule above it that holds whatever the
 * body sends to <PageFooter> (pagination). The bar hides when empty. The body
 * can add title-row actions of its own with <PageActions> (a form's Save).
 */
export function SectionPage({
  title,
  actions,
  children,
  fixed,
}: SectionPageProps) {
  const [footer, setFooter] = useState<HTMLDivElement | null>(null)
  const [actionsSlot, setActionsSlot] = useState<HTMLDivElement | null>(null)
  return (
    <FooterSlot value={footer}>
      <ActionsSlot value={actionsSlot}>
        {/* The rows carry the page gutter themselves, so the footer's rule
            can run edge to edge. */}
        <Main fixed={fixed} className='p-0 sm:px-0 lg:px-0'>
          <div className='flex shrink-0 flex-wrap items-center justify-between gap-x-3 gap-y-2 px-4 pt-3 pb-3 sm:px-6 sm:pt-5 lg:px-7'>
            <h1 className='min-w-0 truncate text-base font-bold tracking-tight sm:text-lg'>
              {title}
            </h1>
            <div
              ref={setActionsSlot}
              className='flex shrink-0 flex-wrap items-center justify-end gap-2 empty:hidden'
            >
              {actions}
            </div>
          </div>
          <div
            className={cn(
              'px-4 pb-4 sm:px-6 lg:px-7',
              fixed && 'flex min-h-0 flex-1 flex-col'
            )}
          >
            {children}
          </div>
          <div
            ref={setFooter}
            className='shrink-0 border-t bg-background px-4 py-2.5 empty:hidden sm:px-6 sm:py-3 lg:px-7'
          />
        </Main>
      </ActionsSlot>
    </FooterSlot>
  )
}

/**
 * Renders into the page's footer bar when inside a <SectionPage>, and in
 * place otherwise (e.g. in tests).
 */
export function PageFooter({ children }: { children: ReactNode }) {
  const slot = useContext(FooterSlot)
  return slot ? createPortal(children, slot) : children
}

/**
 * Renders at the end of the page's title row when inside a <SectionPage>,
 * and in place otherwise (e.g. in tests).
 */
export function PageActions({ children }: { children: ReactNode }) {
  const slot = useContext(ActionsSlot)
  return slot ? createPortal(children, slot) : children
}
