import { useCallback } from 'react'
import {
  type QueryClient,
  hashKey,
  queryOptions,
  useQuery,
} from '@tanstack/react-query'
import { redirect } from '@tanstack/react-router'
import { getMeOptions, getMeQueryKey } from '@/client/@tanstack/react-query.gen'
import type { Me } from '@/client/types.gen'
import { type Permission } from './permissions'

// The signed-in user (GET /api/auth/me) lives in the TanStack Query cache;
// the session itself is an HttpOnly cookie the browser sends for us.

declare module '@tanstack/react-query' {
  interface Register {
    mutationMeta: {
      /** Don't treat a 401 from this mutation as "session lost" (main.tsx). */
      skipSessionCheck?: boolean
    }
  }
}

export const meQueryOptions = () =>
  queryOptions({
    ...getMeOptions(),
    staleTime: 60 * 1000,
    retry: false,
  })

export const meQueryHash = hashKey(getMeQueryKey())

/** Super users pass every check; everyone else needs the exact code. */
export function can(
  me: Me | null | undefined,
  permission: Permission
): boolean {
  return !!me && (me.isSuper || me.permissions.includes(permission))
}

/** Loads `me` if it is not cached yet; throws the API error (e.g. 401). */
export function ensureMe(queryClient: QueryClient): Promise<Me> {
  return queryClient.ensureQueryData(meQueryOptions())
}

/**
 * Route guard for `beforeLoad`: redirects to /403 without the permission.
 * Runs below `_authenticated`, whose guard already loaded `me`.
 */
export async function requirePermission(
  queryClient: QueryClient,
  permission: Permission
) {
  const me = await ensureMe(queryClient)
  if (!can(me, permission)) {
    throw redirect({ to: '/403' })
  }
}

export function useMe() {
  return useQuery(meQueryOptions())
}

/** `can` bound to the current user; false while `me` is not loaded. */
export function useCan() {
  const { data: me } = useMe()
  return useCallback((permission: Permission) => can(me, permission), [me])
}

/** Name to show for a user: the display name, else the email. */
export function displayNameOf(user: { displayName: string; email: string }) {
  return user.displayName || user.email
}

/**
 * Only same-app paths are accepted as a post-sign-in destination, so a crafted
 * `?redirect=` cannot send the user to another site.
 */
export function safeRedirect(target: string | undefined): string {
  if (!target || !target.startsWith('/') || target.startsWith('//')) {
    return '/'
  }
  for (let i = 0; i < target.length; i++) {
    const code = target.charCodeAt(i)
    if (code <= 0x1f || code === 0x7f || code === 0x5c) {
      return '/'
    }
  }
  try {
    if (
      new URL(target, 'https://app.invalid').origin !== 'https://app.invalid'
    ) {
      return '/'
    }
  } catch {
    return '/'
  }
  return target
}
