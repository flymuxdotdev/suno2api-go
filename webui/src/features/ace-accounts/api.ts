import { AxiosError, AxiosHeaders } from 'axios'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import {
  batchGetAceAccountBilling,
  batchImportAceAccounts,
  fetchAceAccountModels,
  importAceAccount,
  listAceAccounts,
  listSunoProxies,
  probeAceAccountModels,
  refreshAceAccountBilling,
  reimportAceAccountToken,
  reorderAceAccounts,
  runAceAccountAction,
  updateAceAccount,
} from '@/client/sdk.gen'
import type {
  AceAccount as AceAccountDto,
  AceAccountModel as AceAccountModelDto,
} from '@/client/types.gen'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'
import { apiErrorMessage } from '@/lib/api-error'
import { useCan } from '@/lib/session'
import type {
  AceAccount,
  AceAccountAction,
  AceAccountBilling,
  AceAccountModel,
  AceTestClip,
  AceTestStreamEvent,
} from './types'

const KEY = ['ace-accounts']
const REFRESH_MS = 30_000

function toBilling(
  dto: AceAccountDto['billing'] | null | undefined
): AceAccountBilling | null {
  if (!dto) return null
  return {
    credits: dto.credits ?? 0,
    refillCredits: dto.refillCredits ?? 0,
    refillAt: dto.refillAt ?? null,
    planName: dto.planName ?? '',
    cycle: dto.cycle ?? '',
    songCost: dto.songCost ?? 4,
    uploadsUsedSec: dto.uploadsUsedSec ?? 0,
    uploadsLimitSec: dto.uploadsLimitSec ?? 0,
    fetchedAt: dto.fetchedAt ?? new Date().toISOString(),
  }
}

function toModel(dto: AceAccountModelDto): AceAccountModel {
  return {
    id: dto.id ?? '',
    name: dto.name ?? dto.id ?? '',
    free: Boolean(dto.free),
    reads: Boolean(dto.reads),
    lossy: Boolean(dto.lossy),
    isDefault: Boolean(dto.isDefault),
  }
}

function toAccount(dto: AceAccountDto): AceAccount {
  return {
    id: dto.id ?? '',
    name: dto.name ?? '',
    note: dto.note ?? '',
    status: dto.status ?? 'active',
    statusMessage: dto.statusMessage || null,
    cooldownUntil: dto.cooldownUntil ?? null,
    cooldownReason: dto.cooldownReason || null,
    tier: dto.tier ?? 'free',
    billing: toBilling(dto.billing),
    billingError: dto.billingError || null,
    priority: dto.priority ?? 0,
    weight: dto.weight ?? 1,
    group: dto.group
      ? { id: dto.group.id ?? '', name: dto.group.name ?? '' }
      : null,
    proxy: dto.proxy
      ? {
          id: dto.proxy.id ?? '',
          name: dto.proxy.name ?? '',
          display: dto.proxy.display ?? '',
        }
      : null,
    tokenExpiresAt: dto.tokenExpiresAt ?? null,
    lastUsedAt: dto.lastUsedAt ?? null,
    createdAt: dto.createdAt ?? new Date().toISOString(),
    successCount: Number(dto.successCount || 0),
    failureCount: Number(dto.failureCount || 0),
    refreshFailureCount: dto.refreshFailureCount ?? 0,
    position: dto.position ?? 0,
    models: (dto.models ?? []).map(toModel),
    modelMapping: dto.modelMapping ?? {},
  }
}

export function useAceAccounts() {
  return useQuery({
    queryKey: KEY,
    queryFn: async () => {
      const { data } = await listAceAccounts({ throwOnError: true })
      return (data.accounts ?? []).map(toAccount)
    },
    refetchInterval: REFRESH_MS,
  })
}

export function useAceProxies() {
  const can = useCan()
  const { data } = useQuery({
    queryKey: ['proxies'],
    queryFn: async () => {
      const { data } = await listSunoProxies({ throwOnError: true })
      return (data.proxies ?? []).map((p) => ({
        id: p.id,
        name: p.name,
        display: `${p.protocol}://${p.host}:${p.port}`,
      }))
    },
    enabled: can('proxy:read'),
  })
  return data ?? []
}

export function useImportAceAccount() {
  const { t } = useTranslation()
  const qc = useQueryClient()
  return useMutation({
    mutationFn: async (input: {
      refreshToken: string
      accessToken?: string
      groupId?: string
      proxyId?: string
      weight?: number
      note?: string
      models?: AceAccountModel[]
      modelMapping?: Record<string, string>
    }) => {
      const { data } = await importAceAccount({
        body: {
          credentials: {
            refreshToken: input.refreshToken,
            accessToken: input.accessToken || '',
          },
          groupId: input.groupId || '',
          proxyId: input.proxyId || '',
          weight: input.weight ?? 1,
          note: input.note || '',
          models: input.models ?? [],
          modelMapping: input.modelMapping ?? {},
        },
        throwOnError: true,
      })
      return toAccount(data)
    },
    onSuccess: (acc) => {
      void qc.invalidateQueries({ queryKey: KEY })
      toast.success(t('Added ACE account {{name}}.', { name: acc.name }))
    },
    onError: (err) => {
      toast.error(apiErrorMessage(err))
    },
  })
}

export function useBatchImportAceAccounts() {
  const { t } = useTranslation()
  const qc = useQueryClient()
  return useMutation({
    mutationFn: async (input: {
      accounts: Array<{ refreshToken: string; accessToken?: string }>
      groupId?: string
      proxyId?: string
      weight?: number
      models?: AceAccountModel[]
      modelMapping?: Record<string, string>
    }) => {
      const { data } = await batchImportAceAccounts({
        body: {
          accounts: input.accounts.map((a) => ({
            refreshToken: a.refreshToken,
            accessToken: a.accessToken || '',
          })),
          groupId: input.groupId || '',
          proxyId: input.proxyId || '',
          weight: input.weight ?? 1,
          models: input.models ?? [],
          modelMapping: input.modelMapping ?? {},
        },
        throwOnError: true,
      })
      return data
    },
    onSuccess: (res) => {
      void qc.invalidateQueries({ queryKey: KEY })
      if (res.failed > 0 && res.imported === 0) {
        toast.error(res.errors?.[0] || t('Batch import failed.'))
        return
      }
      if (res.failed > 0) {
        toast.warning(
          t('Imported {{imported}} ACE accounts ({{failed}} failed).', {
            imported: res.imported,
            failed: res.failed,
          })
        )
        return
      }
      toast.success(
        t('Imported {{count}} ACE accounts.', { count: res.imported })
      )
    },
    onError: (err) => {
      toast.error(apiErrorMessage(err))
    },
  })
}

export function useReorderAceAccounts() {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: async (ids: string[]) => {
      await reorderAceAccounts({ body: { ids }, throwOnError: true })
    },
    onMutate: async (ids) => {
      await qc.cancelQueries({ queryKey: KEY })
      const prev = qc.getQueryData<AceAccount[]>(KEY)
      if (prev) {
        const rank = new Map(ids.map((id, i) => [id, i]))
        const next = [...prev]
          .map((a) => ({
            ...a,
            position: rank.get(a.id) ?? a.position,
          }))
          .sort((a, b) => a.position - b.position)
        qc.setQueryData(KEY, next)
      }
      return { prev }
    },
    onError: (err, _ids, ctx) => {
      if (ctx?.prev) qc.setQueryData(KEY, ctx.prev)
      toast.error(apiErrorMessage(err))
    },
    onSettled: () => {
      void qc.invalidateQueries({ queryKey: KEY })
    },
  })
}

export function useBatchFetchAceBilling() {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: async ({
      ids,
      force = false,
    }: {
      ids: string[]
      force?: boolean
    }) => {
      const { data } = await batchGetAceAccountBilling({
        body: { ids, force },
        throwOnError: true,
      })
      return data
    },
    onSuccess: (res) => {
      qc.setQueryData<AceAccount[]>(KEY, (prev) => {
        if (!prev) return prev
        return prev.map((acc) => {
          const snap = res.items?.[acc.id]
          const errMsg = res.errors?.[acc.id]
          if (!snap && !errMsg) return acc
          return {
            ...acc,
            tier: snap?.tier || acc.tier,
            billing: snap?.billing ? toBilling(snap.billing) : acc.billing,
            billingError: snap?.billingError || errMsg || null,
            cooldownUntil:
              snap?.cooldownUntil !== undefined
                ? (snap.cooldownUntil ?? null)
                : acc.cooldownUntil,
            cooldownReason:
              snap?.cooldownReason !== undefined
                ? snap.cooldownReason || null
                : acc.cooldownReason,
          }
        })
      })
    },
  })
}

export function useReimportAceAccountToken() {
  const { t } = useTranslation()
  const qc = useQueryClient()
  return useMutation({
    mutationFn: async ({
      id,
      refreshToken,
      accessToken,
    }: {
      id: string
      refreshToken: string
      accessToken?: string
    }) => {
      const { data } = await reimportAceAccountToken({
        path: { id },
        body: {
          credentials: {
            refreshToken,
            accessToken: accessToken || '',
          },
        },
        throwOnError: true,
      })
      return toAccount(data)
    },
    onSuccess: () => {
      void qc.invalidateQueries({ queryKey: KEY })
      toast.success(t('ACE Music session updated.'))
    },
    onError: (err) => {
      toast.error(apiErrorMessage(err))
    },
  })
}

export function useUpdateAceAccount() {
  const { t } = useTranslation()
  const qc = useQueryClient()
  return useMutation({
    mutationFn: async (input: {
      id: string
      name: string
      note: string
      priority: number
      weight: number
      groupId?: string
      proxyId?: string
      models?: AceAccountModel[]
      modelMapping?: Record<string, string>
    }) => {
      const { data } = await updateAceAccount({
        path: { id: input.id },
        body: {
          name: input.name,
          note: input.note,
          priority: input.priority,
          weight: input.weight,
          groupId: input.groupId || '',
          proxyId: input.proxyId || '',
          models: input.models ?? [],
          modelMapping: input.modelMapping ?? {},
        },
        throwOnError: true,
      })
      return toAccount(data)
    },
    onSuccess: () => {
      void qc.invalidateQueries({ queryKey: KEY })
      toast.success(t('ACE account updated.'))
    },
    onError: (err) => {
      toast.error(apiErrorMessage(err))
    },
  })
}

export function useAceAccountAction() {
  const { t } = useTranslation()
  const qc = useQueryClient()
  return useMutation({
    mutationFn: async ({
      action,
      ids,
    }: {
      action: AceAccountAction
      ids: string[]
    }) => {
      const { data } = await runAceAccountAction({
        body: { action, ids },
        throwOnError: true,
      })
      return data
    },
    onSuccess: (res) => {
      void qc.invalidateQueries({ queryKey: KEY })
      if ((res.failed ?? 0) > 0 && res.errors?.length) {
        toast.error(res.errors[0])
      } else {
        toast.success(t('Action completed.'))
      }
    },
    onError: (err) => {
      toast.error(apiErrorMessage(err))
    },
  })
}

export function useRefreshAceAccountBilling() {
  const { t } = useTranslation()
  const qc = useQueryClient()
  return useMutation({
    mutationFn: async (id: string) => {
      const { data } = await refreshAceAccountBilling({
        path: { id },
        body: {},
        throwOnError: true,
      })
      return toAccount(data)
    },
    onSuccess: () => {
      void qc.invalidateQueries({ queryKey: KEY })
      toast.success(t('Credits refreshed.'))
    },
    onError: (err) => {
      toast.error(apiErrorMessage(err))
    },
  })
}

export function useProbeAceAccountModels() {
  return useMutation({
    mutationFn: async (input: {
      refreshToken: string
      accessToken?: string
      proxyId?: string
    }) => {
      const { data } = await probeAceAccountModels({
        body: {
          credentials: {
            refreshToken: input.refreshToken,
            accessToken: input.accessToken || '',
          },
          proxyId: input.proxyId || '',
        },
        throwOnError: true,
      })
      return {
        name: data.name ?? '',
        tier: data.tier ?? 'free',
        models: (data.models ?? []).map(toModel),
      }
    },
    onError: (err) => {
      toast.error(apiErrorMessage(err))
    },
  })
}

export function useFetchAceAccountModels() {
  return useMutation({
    mutationFn: async (id: string) => {
      const { data } = await fetchAceAccountModels({
        path: { id },
        body: {},
        throwOnError: true,
      })
      return {
        tier: data.tier ?? 'free',
        models: (data.models ?? []).map(toModel),
      }
    },
    onError: (err) => {
      toast.error(apiErrorMessage(err))
    },
  })
}

export async function streamAceAccountTestGenerate(
  accountId: string,
  input: {
    model: string
    description?: string
    title?: string
    style?: string
    lyrics?: string
    instrumental?: boolean
    duration?: number
  },
  onEvent: (event: AceTestStreamEvent) => void,
  signal?: AbortSignal
): Promise<void> {
  const res = await fetch(
    `/api/admin/ace/accounts/${encodeURIComponent(accountId)}/test-generate/stream`,
    {
      method: 'POST',
      credentials: 'same-origin',
      headers: {
        'Content-Type': 'application/json',
        Accept: 'text/event-stream',
        'X-Requested-With': 'fetch',
      },
      body: JSON.stringify({
        model: input.model || '',
        description: input.description || '',
        title: input.title || '',
        style: input.style || '',
        lyrics: input.lyrics || '',
        instrumental: Boolean(input.instrumental),
        ...(input.duration ? { duration: input.duration } : {}),
      }),
      signal,
    }
  )

  if (!res.ok) {
    let data: unknown = null
    try {
      data = await res.json()
    } catch {
      // non-JSON response
    }
    const error = new AxiosError(`HTTP ${res.status}`)
    error.response = {
      status: res.status,
      statusText: res.statusText,
      headers: {},
      config: { headers: new AxiosHeaders() },
      data,
    }
    throw error
  }

  const reader = res.body?.getReader()
  if (!reader) throw new Error('Streaming response body unavailable')
  const decoder = new TextDecoder()
  let buffer = ''

  const dispatchFrame = (frame: string) => {
    const dataLines: string[] = []
    for (const rawLine of frame.split(/\r?\n/)) {
      if (rawLine.startsWith('data:')) {
        dataLines.push(rawLine.slice(5).trimStart())
      }
    }
    if (dataLines.length === 0) return
    const raw = dataLines.join('\n').trim()
    if (!raw) return
    try {
      const parsed = JSON.parse(raw) as Record<string, unknown>
      const rawClips = Array.isArray(parsed.clips)
        ? (parsed.clips as Record<string, unknown>[])
        : []
      const clips: AceTestClip[] = rawClips.map((c) => ({
        id: String(c.id ?? ''),
        status: String(c.status ?? ''),
        title: String(c.title ?? ''),
        model: String(c.model ?? ''),
        style: String(c.style ?? ''),
        lyrics: String(c.lyrics ?? ''),
        songUrl: String(c.songUrl ?? c.song_url ?? ''),
        audioUrl: String(c.audioUrl ?? c.audio_url ?? ''),
        coverImageUrl: String(c.coverImageUrl ?? c.cover_image_url ?? ''),
        duration:
          c.hasDuration || c.has_duration ? Number(c.duration ?? 0) : null,
        error: String(c.error ?? ''),
      }))
      onEvent({
        stage: String(parsed.stage ?? ''),
        message: String(parsed.message ?? ''),
        elapsedMs: Number(parsed.elapsedMs ?? parsed.elapsed_ms ?? 0),
        requestId: String(parsed.requestId ?? parsed.request_id ?? ''),
        clips,
        error: String(parsed.error ?? ''),
      })
    } catch {
      // ignore malformed frames
    }
  }

  try {
    while (true) {
      const { value, done } = await reader.read()
      if (done) break
      buffer += decoder.decode(value, { stream: true })
      const frames = buffer.split(/\r?\n\r?\n/)
      buffer = frames.pop() ?? ''
      for (const frame of frames) {
        if (frame.trim()) dispatchFrame(frame)
      }
    }
    if (buffer.trim()) dispatchFrame(buffer)
  } finally {
    reader.releaseLock()
  }
}
