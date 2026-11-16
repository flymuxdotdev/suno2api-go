import { type ReactNode } from 'react'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { Toaster } from '@/components/ui/sonner'

/** A fresh client per test: no retries, no shared cache. */
function createTestQueryClient() {
  return new QueryClient({
    defaultOptions: {
      queries: { retry: false },
      mutations: { retry: false },
    },
  })
}

/**
 * Wraps `ui` for components that use TanStack Query, with the app's toaster
 * so tests can see toasts as the user does.
 */
export function withQueryClient(
  ui: ReactNode,
  client: QueryClient = createTestQueryClient()
) {
  return (
    <QueryClientProvider client={client}>
      {ui}
      <Toaster />
    </QueryClientProvider>
  )
}
