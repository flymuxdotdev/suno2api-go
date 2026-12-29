import { createContext, useContext, useState } from 'react'
import { getCookie } from '@/lib/cookies'

type Collapsible = 'offcanvas' | 'icon' | 'none'

const LAYOUT_COLLAPSIBLE_COOKIE_NAME = 'layout_collapsible'
const DEFAULT_COLLAPSIBLE: Collapsible = 'icon'

function isCollapsible(value: string | undefined): value is Collapsible {
  return value === 'offcanvas' || value === 'icon' || value === 'none'
}

type LayoutContextType = {
  collapsible: Collapsible
}

const LayoutContext = createContext<LayoutContextType | null>(null)

type LayoutProviderProps = {
  children: React.ReactNode
}

export function LayoutProvider({ children }: LayoutProviderProps) {
  const [collapsible] = useState<Collapsible>(() => {
    const saved = getCookie(LAYOUT_COLLAPSIBLE_COOKIE_NAME)
    return isCollapsible(saved) ? saved : DEFAULT_COLLAPSIBLE
  })

  return <LayoutContext value={{ collapsible }}>{children}</LayoutContext>
}

// Define the hook for the provider
// eslint-disable-next-line react-refresh/only-export-components
export function useLayout() {
  const context = useContext(LayoutContext)
  if (!context) {
    throw new Error('useLayout must be used within a LayoutProvider')
  }
  return context
}
