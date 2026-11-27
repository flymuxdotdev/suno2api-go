import { useCallback } from 'react'
import { useQueryClient } from '@tanstack/react-query'
import { useRouter } from '@tanstack/react-router'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'
import { displayNameOf, meQueryOptions, safeRedirect } from '@/lib/session'

/**
 * After the backend set the session cookie: drop anything cached for a
 * previous user, load `me`, greet, and go to the requested page.
 */
export function useCompleteSignIn() {
  const { t } = useTranslation()
  const queryClient = useQueryClient()
  const router = useRouter()

  return useCallback(
    async (redirectTo?: string) => {
      queryClient.removeQueries({ type: 'inactive' })
      const me = await queryClient.fetchQuery(meQueryOptions())
      toast.success(
        t('Welcome back, {{name}}', { name: displayNameOf(me.user) })
      )
      const dest = safeRedirect(redirectTo)
      // `/swagger` is served by the backend outside the SPA router.
      if (dest === '/swagger' || /^\/swagger[/?#]/.test(dest)) {
        window.location.replace(dest)
        return
      }
      // `redirect` is a full in-app href (path + search), so use history.
      router.history.replace(dest)
    },
    [queryClient, router, t]
  )
}
