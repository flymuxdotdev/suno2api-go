import type { CreateClientConfig } from '@/client/client.gen'

/**
 * Runtime config for the generated API client (`src/client`), wired in via
 * `runtimeConfigPath` in openapi-ts.config.ts.
 *
 * - Same origin: requests go to `/api/...` on the page's origin (the Vite
 *   proxy in dev, the backend itself in production), so no base URL.
 * - The session is an HttpOnly cookie, hence `withCredentials`.
 * - The backend rejects every non-GET request without this header
 *   (403 `csrf_failed`); a cross-site form cannot set it.
 */
export const createClientConfig: CreateClientConfig = (config) => ({
  ...config,
  withCredentials: true,
  headers: {
    ...config?.headers,
    'X-Requested-With': 'XMLHttpRequest',
  },
})
