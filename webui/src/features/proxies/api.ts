import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'
import {
  addMockProxies,
  deleteMockProxies,
  editMockProxy,
  mockProxies,
  mockProxyAccounts,
  setMockProxiesStatus,
  testMockProxies,
} from './data/mock'
import type { ProxyInput } from './data/types'

const KEY = ['proxies']
const delay = (ms: number) => new Promise((r) => setTimeout(r, ms))

/**
 * Every managed proxy. Served by the mock until the backend has a proxies
 * endpoint; the page filters and pages it in the browser for now.
 */
export function useProxies() {
  return useQuery({
    queryKey: KEY,
    queryFn: async () => {
      await delay(250)
      return mockProxies()
    },
  })
}

/** The accounts bound to one proxy. */
export function useProxyAccounts(id: string | null) {
  return useQuery({
    queryKey: [...KEY, id, 'accounts'],
    queryFn: async () => {
      await delay(200)
      return mockProxyAccounts(id!)
    },
    enabled: id !== null,
  })
}

export function useAddProxies() {
  const { t } = useTranslation()
  const queryClient = useQueryClient()
  return useMutation({
    mutationFn: async (inputs: ProxyInput[]) => {
      await delay(400)
      return addMockProxies(inputs)
    },
    onSuccess: async (count) => {
      await queryClient.invalidateQueries({ queryKey: KEY })
      toast.success(t('Added {{count}} proxies', { count }))
    },
  })
}

export function useUpdateProxy() {
  const { t } = useTranslation()
  const queryClient = useQueryClient()
  return useMutation({
    mutationFn: async ({ id, input }: { id: string; input: ProxyInput }) => {
      await delay(300)
      editMockProxy(id, input)
    },
    onSuccess: async () => {
      await queryClient.invalidateQueries({ queryKey: KEY })
      toast.success(t('Proxy saved'))
    },
  })
}

/** Deletes proxies; ones still used by accounts are skipped. */
export function useDeleteProxies() {
  const { t } = useTranslation()
  const queryClient = useQueryClient()
  return useMutation({
    mutationFn: async (ids: string[]) => {
      await delay(300)
      return deleteMockProxies(ids)
    },
    onSuccess: async ({ deleted, skipped }) => {
      await queryClient.invalidateQueries({ queryKey: KEY })
      if (deleted > 0)
        toast.success(t('Deleted {{count}} proxies', { count: deleted }))
      if (skipped > 0)
        toast.error(
          deleted === 0 && skipped === 1
            ? t('Accounts still use this proxy, so it cannot be deleted.')
            : t('Skipped {{count}} proxies still used by accounts', {
                count: skipped,
              })
        )
    },
  })
}

export function useSetProxiesStatus() {
  const queryClient = useQueryClient()
  return useMutation({
    mutationFn: async ({
      ids,
      status,
    }: {
      ids: string[]
      status: 'active' | 'disabled'
    }) => {
      await delay(250)
      setMockProxiesStatus(ids, status)
    },
    onSuccess: () => queryClient.invalidateQueries({ queryKey: KEY }),
  })
}

/**
 * Checks proxies: connectivity, latency, the exit IP and its region, and
 * whether suno.com answers through them (or asks for a captcha).
 */
export function useTestProxies() {
  const { t } = useTranslation()
  const queryClient = useQueryClient()
  return useMutation({
    mutationFn: async (ids: string[]) => {
      await delay(700)
      return testMockProxies(ids)
    },
    onSuccess: async (tested) => {
      await queryClient.invalidateQueries({ queryKey: KEY })
      if (tested.length === 1) {
        const check = tested[0].check
        if (check?.ok)
          toast.success(
            t('Proxy works: {{latency}} ms, exit IP {{ip}}', {
              latency: check.latencyMs,
              ip: check.exitIp,
            })
          )
        else toast.error(check?.error ?? t('Proxy test failed'))
        return
      }
      const ok = tested.filter((p) => p.check?.ok).length
      toast.success(
        t('Tested {{count}} proxies: {{ok}} working, {{failed}} failing', {
          count: tested.length,
          ok,
          failed: tested.length - ok,
        })
      )
    },
  })
}
