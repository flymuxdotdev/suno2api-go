import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'
import {
  GROUPS,
  PROXIES,
  addMockAccount,
  mockAccounts,
  reorderMockAccounts,
  updateMockAccounts,
} from './data/mock'
import type {
  AccountCredentials,
  AccountPatch,
  McpAuthFlow,
} from './data/types'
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
              refreshFailureCount: 0,
              tokenExpiresAt: new Date(now + 60 * 60_000).toISOString(),
            }
          case 'resetSuccess':
            return { ...a, successCount: 0 }
          case 'resetFailures':
            return { ...a, failureCount: 0, refreshFailureCount: 0 }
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

/** Saves the edit dialog's changes. */
export function useUpdateAccount() {
  const { t } = useTranslation()
  const queryClient = useQueryClient()
  return useMutation({
    mutationFn: async ({ id, patch }: { id: string; patch: AccountPatch }) => {
      await delay(300)
      const { groupId, proxyId, ...rest } = patch
      updateMockAccounts([id], (a) => ({
        ...a,
        ...rest,
        group: GROUPS.find((g) => g.id === groupId) ?? null,
        proxy: PROXIES.find((p) => p.id === proxyId) ?? null,
      }))
    },
    onSuccess: async () => {
      await queryClient.invalidateQueries({ queryKey: KEY })
      toast.success(t('Account saved'))
    },
  })
}

/**
 * Saves a drag: `ids` (the page's cards in their new order) take the
 * positions they held between them. The list shows the new order at once.
 */
export function useReorderAccounts() {
  const queryClient = useQueryClient()
  return useMutation({
    mutationFn: async (ids: string[]) => {
      reorderMockAccounts(ids)
      queryClient.setQueryData(KEY, mockAccounts())
      await delay(200)
    },
    onSettled: () => queryClient.invalidateQueries({ queryKey: KEY }),
  })
}

/**
 * Replaces an account's tokens (its Clerk session, or its MCP grant). The
 * backend will check them with Suno before saving, so a bad token is
 * rejected rather than stored.
 */
export function useReimportToken() {
  const { t } = useTranslation()
  const queryClient = useQueryClient()
  return useMutation({
    mutationFn: async ({
      id,
      credentials,
    }: {
      id: string
      credentials: AccountCredentials
    }) => {
      await delay(500)
      const now = Date.now()
      updateMockAccounts([id], (a) => ({
        ...a,
        mcp:
          credentials.type === 'mcp' && a.mcp
            ? { ...a.mcp, clientId: grantClientId(credentials.grant) }
            : a.mcp,
        status: a.status === 'error' ? 'active' : a.status,
        statusMessage: null,
        refreshFailureCount: 0,
        tokenExpiresAt: new Date(now + 60 * 60_000).toISOString(),
      }))
    },
    onSuccess: async () => {
      await queryClient.invalidateQueries({ queryKey: KEY })
      toast.success(t('Token re-imported'))
    },
  })
}

/**
 * Imports an account from OAuth (web session) or MCP credentials. The
 * backend will check them with Suno first, so a bad token is rejected
 * rather than stored.
 */
export function useImportAccount() {
  const { t } = useTranslation()
  const queryClient = useQueryClient()
  return useMutation({
    mutationFn: async (input: {
      credentials: AccountCredentials
      groupId: string | null
      weight: number
      proxyId: string | null
    }) => {
      await delay(500)
      return addMockAccount({
        authType: input.credentials.type,
        clientId:
          input.credentials.type === 'mcp'
            ? grantClientId(input.credentials.grant)
            : null,
        group: GROUPS.find((g) => g.id === input.groupId) ?? null,
        weight: input.weight,
        proxy: PROXIES.find((p) => p.id === input.proxyId) ?? null,
      })
    },
    onSuccess: async (account) => {
      await queryClient.invalidateQueries({ queryKey: KEY })
      toast.success(t('Imported {{name}}', { name: account.name }))
    },
  })
}

// Mock of the server's pending MCP authorizations: flow id → client id.
const flows = new Map<string, string>()

/** The client a grant belongs to (a started flow's, or the pasted one). */
function grantClientId(
  grant: Extract<AccountCredentials, { type: 'mcp' }>['grant']
) {
  return 'clientId' in grant
    ? grant.clientId
    : (flows.get(grant.flowId) ?? 'client_unknown')
}

const random = () => Math.random().toString(36).slice(2, 12)

/** Imports many accounts with the same group, weight and proxy. */
export function useBatchImport() {
  const { t } = useTranslation()
  const queryClient = useQueryClient()
  return useMutation({
    mutationFn: async (input: {
      accounts: AccountCredentials[]
      groupId: string | null
      weight: number
      proxyId: string | null
    }) => {
      await delay(600)
      const group = GROUPS.find((g) => g.id === input.groupId) ?? null
      const proxy = PROXIES.find((p) => p.id === input.proxyId) ?? null
      for (const credentials of input.accounts) {
        addMockAccount({
          authType: credentials.type,
          clientId:
            credentials.type === 'mcp'
              ? grantClientId(credentials.grant)
              : null,
          group,
          weight: input.weight,
          proxy,
        })
      }
      return input.accounts.length
    },
    onSuccess: async (count) => {
      await queryClient.invalidateQueries({ queryKey: KEY })
      toast.success(t('Imported {{count}} accounts', { count }))
    },
  })
}

/**
 * Starts an MCP authorization: the server registers an OAuth client with
 * Suno and returns the link to open. Approving it redirects to a localhost
 * callback whose URL (or code) is pasted back, as sub2api does for OpenAI.
 */
export function useStartMcpAuth() {
  return useMutation({
    mutationFn: async (): Promise<McpAuthFlow> => {
      await delay(400)
      const flowId = random()
      const clientId = `client_${random()}`
      const state = random()
      flows.set(flowId, clientId)
      const params = new URLSearchParams({
        client_id: clientId,
        response_type: 'code',
        redirect_uri: 'http://localhost:8941/callback',
        scope:
          'api:v0 credits:spend download library:read library:search library:write offline_access profile:read',
        state,
        code_challenge: random() + random(),
        code_challenge_method: 'S256',
      })
      return {
        flowId,
        state,
        authUrl: `https://studio-api-prod.suno.com/api/v2/external/oauth/authorize/?${params}`,
      }
    },
  })
}

/**
 * Reads an account's billing info (credits, downloads, models) again from
 * Suno. No toast: the dialogs show when it was read.
 */
export function useRefreshBilling() {
  const queryClient = useQueryClient()
  return useMutation({
    mutationFn: async (id: string) => {
      await delay(500)
      const now = new Date().toISOString()
      updateMockAccounts([id], (a) =>
        a.billing ? { ...a, billing: { ...a.billing, fetchedAt: now } } : a
      )
    },
    onSuccess: () => queryClient.invalidateQueries({ queryKey: KEY }),
  })
}

/** The managed proxies an account can use (the proxies page owns them). */
export function useProxies() {
  return PROXIES
}

/** The groups an account can join (the groups page will own these). */
export function useAccountGroups() {
  return GROUPS
}
