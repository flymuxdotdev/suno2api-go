import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import {
  createSunoProxies,
  deleteSunoProxies,
  listSunoProxies,
  listSunoProxyAccounts,
  setSunoProxiesStatus,
  testSunoProxies,
  updateSunoProxy,
} from '@/client/sdk.gen'
import type {
  SunoProxy as SunoProxyDto,
  SunoProxyInput as SunoProxyInputDto,
} from '@/client/types.gen'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'
import { apiErrorMessage } from '@/lib/api-error'
import type { Proxy, ProxyCheck, ProxyInput, ProxyProtocol } from './data/types'

const KEY = ['proxies']

function toCheck(
  dto: SunoProxyDto['check'] | null | undefined
): ProxyCheck | null {
  if (!dto) return null
  const suno =
    dto.suno === 'ok' || dto.suno === 'captcha' || dto.suno === 'blocked'
      ? dto.suno
      : null
  return {
    ok: dto.ok,
    latencyMs: dto.hasLatency ? dto.latencyMs : null,
    exitIp: dto.exitIp || null,
    country: dto.country || null,
    city: dto.city || null,
    suno,
    error: dto.error || null,
    checkedAt: dto.checkedAt,
  }
}

function toProxy(dto: SunoProxyDto): Proxy {
  return {
    id: dto.id,
    name: dto.name,
    protocol: dto.protocol as ProxyProtocol,
    host: dto.host,
    port: dto.port,
    username: dto.username || null,
    hasAuth: dto.hasAuth,
    status: dto.status,
    check: toCheck(dto.check),
    accountCount: dto.accountCount,
    maxAccounts: dto.hasMaxAccounts ? dto.maxAccounts : null,
    expiresAt: dto.expiresAt ?? null,
    fallback: dto.fallback,
    backupProxyId: dto.backupProxyId || null,
    upstreamProxyId: dto.upstreamProxyId || null,
    note: dto.note,
    createdAt: dto.createdAt,
  }
}

function toProxyInput(input: ProxyInput): SunoProxyInputDto {
  return {
    name: input.name,
    protocol: input.protocol,
    host: input.host,
    port: input.port,
    username: input.username,
    password: input.password,
    hasMaxAccounts: input.maxAccounts !== null,
    maxAccounts: input.maxAccounts ?? 0,
    expiresAt: input.expiresAt ?? undefined,
    fallback: input.fallback,
    backupProxyId: input.backupProxyId ?? '',
    upstreamProxyId: input.upstreamProxyId ?? '',
    note: input.note,
  }
}

/** Every managed outbound proxy from the backend. */
export function useProxies() {
  return useQuery({
    queryKey: KEY,
    queryFn: async () => {
      const { data } = await listSunoProxies({ throwOnError: true })
      return data.proxies ?? []
    },
    select: (proxies) => proxies.map(toProxy),
  })
}

/** The accounts bound to one proxy. */
export function useProxyAccounts(id: string | null) {
  return useQuery({
    queryKey: [...KEY, id, 'accounts'],
    queryFn: async () => {
      const { data } = await listSunoProxyAccounts({
        path: { id: id! },
        throwOnError: true,
      })
      return data.accounts ?? []
    },
    enabled: id !== null,
  })
}

export function useAddProxies() {
  const { t } = useTranslation()
  const queryClient = useQueryClient()
  return useMutation({
    mutationFn: async (inputs: ProxyInput[]) => {
      const { data } = await createSunoProxies({
        body: { proxies: inputs.map(toProxyInput) },
        throwOnError: true,
      })
      return data.created
    },
    onSuccess: async (count) => {
      await queryClient.invalidateQueries({ queryKey: KEY })
      toast.success(t('Added {{count}} proxies', { count }))
    },
    onError: (err) => {
      toast.error(apiErrorMessage(err))
    },
  })
}

export function useUpdateProxy() {
  const { t } = useTranslation()
  const queryClient = useQueryClient()
  return useMutation({
    mutationFn: async ({ id, input }: { id: string; input: ProxyInput }) => {
      const { data } = await updateSunoProxy({
        path: { id },
        body: { proxy: toProxyInput(input) },
        throwOnError: true,
      })
      return toProxy(data)
    },
    onSuccess: async () => {
      await Promise.all([
        queryClient.invalidateQueries({ queryKey: KEY }),
        queryClient.invalidateQueries({ queryKey: ['accounts'] }),
      ])
      toast.success(t('Proxy saved'))
    },
    onError: (err) => {
      toast.error(apiErrorMessage(err))
    },
  })
}

/** Deletes proxies; ones still used by accounts are skipped. */
export function useDeleteProxies() {
  const { t } = useTranslation()
  const queryClient = useQueryClient()
  return useMutation({
    mutationFn: async (ids: string[]) => {
      const { data } = await deleteSunoProxies({
        body: { ids },
        throwOnError: true,
      })
      return data
    },
    onSuccess: async ({ deleted, skipped }) => {
      await queryClient.invalidateQueries({ queryKey: KEY })
      if (deleted > 0)
        toast.success(t('Deleted {{count}} proxies', { count: deleted }))
      if (skipped > 0)
        toast.error(
          deleted === 0 && skipped === 1
            ? t(
                'Accounts or other proxies still use this proxy, so it cannot be deleted.'
              )
            : t(
                'Skipped {{count}} proxies still used by accounts or other proxies',
                {
                  count: skipped,
                }
              )
        )
    },
    onError: (err) => {
      toast.error(apiErrorMessage(err))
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
      await setSunoProxiesStatus({
        body: { ids, status },
        throwOnError: true,
      })
    },
    onSuccess: () => queryClient.invalidateQueries({ queryKey: KEY }),
    onError: (err) => {
      toast.error(apiErrorMessage(err))
    },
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
      const { data } = await testSunoProxies({
        body: { ids },
        throwOnError: true,
      })
      return (data.proxies ?? []).map(toProxy)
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
    onError: (err) => {
      toast.error(apiErrorMessage(err))
    },
  })
}
