import { StrictMode } from 'react'
import ReactDOM from 'react-dom/client'
import { isAxiosError } from 'axios'
import {
  MutationCache,
  QueryCache,
  QueryClient,
  QueryClientProvider,
} from '@tanstack/react-query'
import { RouterProvider, createRouter } from '@tanstack/react-router'
import i18n from '@/i18n/config'
// Styles: the bundled font first so the theme's font stack can use it.
import '@fontsource-variable/inter'
import { toast } from 'sonner'
import { isUnauthorized } from '@/lib/api-error'
import { handleServerError } from '@/lib/handle-server-error'
import { meQueryHash } from '@/lib/session'
import { ThemePresetProvider } from './context/theme-preset-provider'
import { ThemeProvider } from './context/theme-provider'
// Generated Routes
import { routeTree } from './routeTree.gen'
import './styles/index.css'

const isClientError = (error: unknown) => {
  const status = isAxiosError(error) ? error.response?.status : undefined
  return status !== undefined && status >= 400 && status < 500
}

const queryClient = new QueryClient({
  defaultOptions: {
    queries: {
      retry: (failureCount, error) => {
        // eslint-disable-next-line no-console
        if (import.meta.env.DEV) console.log({ failureCount, error })

        if (import.meta.env.DEV) return false
        return failureCount < 3 && !isClientError(error)
      },
      refetchOnWindowFocus: import.meta.env.PROD,
      staleTime: 10 * 1000, // 10s
    },
    mutations: {
      // Default for mutations without their own onError (forms that show
      // errors inline define one).
      onError: (error) => {
        if (!isUnauthorized(error)) handleServerError(error)
      },
    },
  },
  queryCache: new QueryCache({
    onError: (error, query) => {
      if (isUnauthorized(error)) {
        // The first /me fetch is the route guard's job: it redirects to
        // sign-in with the location the user was heading to.
        const firstMeFetch =
          query.queryHash === meQueryHash && query.state.data === undefined
        if (!firstMeFetch) void onSessionLost()
        return
      }
      handleServerError(error)
    },
  }),
  mutationCache: new MutationCache({
    onError: (error, _variables, _context, mutation) => {
      if (isUnauthorized(error) && !mutation.meta?.skipSessionCheck) {
        void onSessionLost()
      }
    },
  }),
})

// Create a new router instance
const router = createRouter({
  routeTree,
  context: { queryClient },
  defaultPreload: 'intent',
  defaultPreloadStaleTime: 0,
})

let redirectingToSignIn = false

/** The session cookie expired or was revoked: back to sign-in. */
async function onSessionLost() {
  const { pathname, href } = router.state.location
  if (redirectingToSignIn || pathname === '/sign-in') return
  redirectingToSignIn = true
  toast.error(i18n.t('Session expired!'))
  try {
    await router.navigate({ to: '/sign-in', search: { redirect: href } })
  } finally {
    // Reset only after the signed-in pages unmounted, or they would refetch.
    await queryClient.resetQueries()
    redirectingToSignIn = false
  }
}

// Register the router instance for type safety
declare module '@tanstack/react-router' {
  interface Register {
    router: typeof router
  }
}

// Render the app
const rootElement = document.getElementById('root')!
if (!rootElement.innerHTML) {
  const root = ReactDOM.createRoot(rootElement)
  root.render(
    <StrictMode>
      <QueryClientProvider client={queryClient}>
        <ThemeProvider>
          <ThemePresetProvider>
            <RouterProvider router={router} />
          </ThemePresetProvider>
        </ThemeProvider>
      </QueryClientProvider>
    </StrictMode>
  )
}
