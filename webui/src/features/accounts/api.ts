import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'
import { mockAccounts, updateMockAccounts } from './data/mock'
import { ACTION_LABELS, type AccountAction } from './lib/state'

const KEY = ['accounts']
const REFRESH_MS = 30_000

const delay = (ms: number) => new Promise((r) => setTimeout(r, ms))

/**
 * The whole account pool. Served by the mock until the backend has an
 * accounts endpoint; the page filters, sorts and pages it in the browser
 * for now, which a large pool will move to the server.
 */
export function useAccounts() {
  return useQuery({
    queryKey: KEY,
    queryFn: async () => {
      await delay(250)
      return mockAccounts()
    },
    refetchInterval: REFRESH_MS,
  })
}

/** Runs an action on some accounts (one, or the selection). */
export function useAccountAction() {
  const { t } = useTranslation()
  const queryClient = useQueryClient()
  return useMutation({
    mutationFn: async ({
      action,
      ids,
    }: {
      action: AccountAction
      ids: string[]
    }) => {
      await delay(300)
      const now = Date.now()
      updateMockAccounts(ids, (a) => {
        switch (action) {
          case 'enable':
            return { ...a, status: 'active', statusMessage: null }
          case 'disable':
            return { ...a, status: 'disabled' }
          case 'delete':
            return null
          case 'clearCooldown':
            return { ...a, cooldownUntil: null, cooldownReason: null }
          case 'refreshBilling':
            return a.billing
              ? {
                  ...a,
                  billing: {
                    ...a.billing,
                    fetchedAt: new Date(now).toISOString(),
                  },
                }
              : a
          case 'refreshToken':
            return {
              ...a,
              status: a.status === 'error' ? 'active' : a.status,
              statusMessage: null,
              tokenExpiresAt: new Date(now + 60 * 60_000).toISOString(),
            }
          case 'test':
            return a
        }
      })
    },
    onSuccess: async (_, { action, ids }) => {
      await queryClient.invalidateQueries({ queryKey: KEY })
      toast.success(
        `${t(ACTION_LABELS[action])} · ${t('{{count}} accounts', { count: ids.length })}`
      )
    },
  })
}
