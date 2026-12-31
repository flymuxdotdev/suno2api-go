import { createContext, useContext, useState, type ReactNode } from 'react'
import { createPortal } from 'react-dom'
import { cn } from '@/lib/utils'
import { Main } from './main'

const FooterSlot = createContext<HTMLElement | null>(null)
const ActionsSlot = createContext<HTMLElement | null>(null)
const FloatingSlot = createContext<HTMLElement | null>(null)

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
 * can add title-row actions of its own with <PageActions> (a form's Save) and
 * float a bottom bar over the foot of the body with <PageFloating>.
 */
export function SectionPage({
  title,
  actions,
  children,
  fixed,
}: SectionPageProps) {
  const [footer, setFooter] = useState<HTMLDivElement | null>(null)
  const [actionsSlot, setActionsSlot] = useState<HTMLDivElement | null>(null)
  const [floatingSlot, setFloatingSlot] = useState<HTMLDivElement | null>(null)
  return (
    <FooterSlot value={footer}>
      <ActionsSlot value={actionsSlot}>
        <FloatingSlot value={floatingSlot}>
          {/* The rows carry the page gutter themselves, so the footer's rule
              can run edge to edge. */}
          <Main
            fixed={fixed}
            className={cn(
              'p-0 sm:px-0 lg:px-0',
              !fixed && 'flex flex-1 flex-col'
            )}
          >
            <div className='flex shrink-0 flex-wrap items-center justify-between gap-x-3 gap-y-2 px-4 pt-3 pb-3 sm:px-6 sm:pt-5 lg:px-7'>
              <h1 className='min-w-0 truncate font-display text-base font-semibold tracking-tight sm:text-lg'>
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
                'relative flex flex-1 flex-col px-4 pb-4 sm:px-6 lg:px-7',
                fixed && 'min-h-0'
              )}
            >
              {children}
              <div
                ref={setFloatingSlot}
                className={cn(
                  'pointer-events-none z-20 flex justify-center empty:hidden',
                  fixed
                    ? 'absolute inset-x-4 bottom-6 sm:inset-x-6 lg:inset-x-7'
                    : 'sticky bottom-6 mt-auto mb-2 h-0 items-end overflow-visible'
                )}
              />
            </div>
            <div
              ref={setFooter}
              className='shrink-0 border-t border-border bg-pane px-4 py-2.5 empty:hidden sm:px-6 sm:py-3 lg:px-7'
            />
          </Main>
        </FloatingSlot>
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

/**
 * Renders in the floating bottom bar slot when inside a <SectionPage>, and in
 * place otherwise (e.g. in tests).
 */
export function PageFloating({ children }: { children: ReactNode }) {
  const slot = useContext(FloatingSlot)
  return slot ? (
    createPortal(children, slot)
  ) : (
    <div className='pointer-events-none sticky bottom-6 z-20 flex justify-center'>
      {children}
    </div>
  )
}
