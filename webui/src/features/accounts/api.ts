import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import {
  batchImportSunoAccounts,
  getSunoAccountTestClip,
  importSunoAccount,
  listSunoAccounts,
  listSunoProxies,
  refreshSunoAccountBilling,
  reimportSunoAccountToken,
  reorderSunoAccounts,
  runSunoAccountAction,
  startMcpAuth,
  testSunoAccountGenerate,
  updateSunoAccount,
} from '@/client/sdk.gen'
import type {
  AccountCredentialsInput,
  SunoAccount as SunoAccountDto,
} from '@/client/types.gen'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'
import { apiErrorMessage } from '@/lib/api-error'
import type {
  AccountBilling,
  AccountCredentials,
  AccountPatch,
  McpAuthFlow,
  SunoAccount,
} from './data/types'
import { ACTION_LABELS, type AccountAction } from './lib/state'

const KEY = ['accounts']
const REFRESH_MS = 30_000
const HEALTH_BUCKETS = 20

function toBilling(
  dto: SunoAccountDto['billing'] | null | undefined
): AccountBilling | null {
  if (!dto) return null
  const period =
    dto.billingPeriod === 'month' || dto.billingPeriod === 'year'
      ? dto.billingPeriod
      : null
  return {
    credits: dto.credits,
    monthlyUsage: dto.monthlyUsage,
    monthlyLimit: dto.monthlyLimit,
    visualCredits: dto.visualCredits,
    downloadsRemaining: dto.downloadsRemaining,
    billingPeriod: period,
    nextBillingAt: dto.nextBillingAt ?? null,
    isPastDue: dto.isPastDue,
    replenish: dto.replenish
      ? {
          credits: dto.replenish.credits,
          intervalSecs: dto.replenish.intervalSecs,
        }
      : null,
    fetchedAt: dto.fetchedAt,
  }
}

function toAccount(dto: SunoAccountDto): SunoAccount {
  const health: (number | null)[] =
    dto.health && dto.health.length > 0
      ? dto.health.map((b) => (b.hasData ? b.rate : null))
      : Array.from({ length: HEALTH_BUCKETS }, () => null)

  return {
    id: dto.id,
    name: dto.name,
    note: dto.note,
    authType: dto.authType,
    mcp: dto.mcp
      ? { clientId: dto.mcp.clientId, scopes: dto.mcp.scopes ?? [] }
      : null,
    status: dto.status,
    statusMessage: dto.statusMessage || null,
    cooldownUntil: dto.cooldownUntil ?? null,
    cooldownReason: dto.cooldownReason || null,
    tier: dto.tier,
    billing: toBilling(dto.billing),
    billingError: dto.billingError || null,
    priority: dto.priority,
    weight: dto.weight,
    group: dto.group ? { id: dto.group.id, name: dto.group.name } : null,
    proxy: dto.proxy
      ? {
          id: dto.proxy.id,
          name: dto.proxy.name,
          display: dto.proxy.display,
        }
      : null,
    tokenExpiresAt: dto.tokenExpiresAt ?? dto.createdAt,
    lastUsedAt: dto.lastUsedAt ?? null,
    createdAt: dto.createdAt,
    successCount: Number(dto.successCount || 0),
    failureCount: Number(dto.failureCount || 0),
    refreshFailureCount: dto.refreshFailureCount,
    position: dto.position,
    health,
    models: (dto.models ?? []).map((m) => ({
      name: m.name,
      mv: m.mv,
      label: m.label,
      description: m.description,
      isDefault: m.isDefault,
    })),
    todayTasks: dto.todayTasks,
    rpm: dto.rpm,
  }
}

function toCredentialsInput(
  credentials: AccountCredentials
): AccountCredentialsInput {
  if (credentials.type === 'oauth') {
    return {
      authType: 'oauth',
      oauthRefreshToken: credentials.refreshToken,
      oauthSessionId: credentials.sessionId,
    }
  }
  if ('flowId' in credentials.grant) {
    return {
      authType: 'mcp',
      mcpFlowId: credentials.grant.flowId,
      mcpCode: credentials.grant.code,
    }
  }
  return {
    authType: 'mcp',
    mcpClientId: credentials.grant.clientId,
    mcpRefreshToken: credentials.grant.refreshToken,
  }
}

/** The upstream Suno account pool from the backend. */
export function useAccounts() {
  return useQuery({
    queryKey: KEY,
    queryFn: async () => {
      const { data } = await listSunoAccounts({ throwOnError: true })
      return (data.accounts ?? []).map(toAccount)
    },
    refetchInterval: REFRESH_MS,
  })
}

/** Runs an action on one or more accounts. */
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
      const { data } = await runSunoAccountAction({
        body: { action, ids },
        throwOnError: true,
      })
      return data
    },
    onSuccess: async (res, { action }) => {
      await queryClient.invalidateQueries({ queryKey: KEY })
      if (res.failed > 0 && res.succeeded === 0) {
        toast.error(res.errors[0] || t('Something went wrong!'))
        return
      }
      if (res.failed > 0) {
        toast.warning(
          `${t(ACTION_LABELS[action])} · ${t('{{count}} accounts', { count: res.succeeded })} (${res.failed} failed)`
        )
        return
      }
      toast.success(
        `${t(ACTION_LABELS[action])} · ${t('{{count}} accounts', { count: res.succeeded })}`
      )
    },
    onError: (err) => {
      toast.error(apiErrorMessage(err))
    },
  })
}

/** Saves the edit dialog's changes. */
export function useUpdateAccount() {
  const { t } = useTranslation()
  const queryClient = useQueryClient()
  return useMutation({
    mutationFn: async ({ id, patch }: { id: string; patch: AccountPatch }) => {
      const { data } = await updateSunoAccount({
        path: { id },
        body: {
          name: patch.name,
          note: patch.note,
          priority: patch.priority,
          weight: patch.weight,
          groupId: patch.groupId ?? '',
          proxyId: patch.proxyId ?? '',
        },
        throwOnError: true,
      })
      return toAccount(data)
    },
    onSuccess: async () => {
      await queryClient.invalidateQueries({ queryKey: KEY })
      toast.success(t('Account saved'))
    },
    onError: (err) => {
      toast.error(apiErrorMessage(err))
    },
  })
}

/** Saves a drag reorder of the page's cards. */
export function useReorderAccounts() {
  const queryClient = useQueryClient()
  return useMutation({
    mutationFn: async (ids: string[]) => {
      await reorderSunoAccounts({ body: { ids }, throwOnError: true })
    },
    onSettled: () => queryClient.invalidateQueries({ queryKey: KEY }),
    onError: (err) => {
      toast.error(apiErrorMessage(err))
    },
  })
}

/** Replaces an account's credentials after validating them with Suno. */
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
      const { data } = await reimportSunoAccountToken({
        path: { id },
        body: { credentials: toCredentialsInput(credentials) },
        throwOnError: true,
      })
      return toAccount(data)
    },
    onSuccess: async () => {
      await queryClient.invalidateQueries({ queryKey: KEY })
      toast.success(t('Token re-imported'))
    },
    onError: (err) => {
      toast.error(apiErrorMessage(err))
    },
  })
}

/** Imports a single account after validating its credentials with Suno. */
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
      const { data } = await importSunoAccount({
        body: {
          credentials: toCredentialsInput(input.credentials),
          groupId: input.groupId ?? '',
          weight: input.weight,
          proxyId: input.proxyId ?? '',
        },
        throwOnError: true,
      })
      return toAccount(data)
    },
    onSuccess: async (account) => {
      await queryClient.invalidateQueries({ queryKey: KEY })
      toast.success(t('Imported {{name}}', { name: account.name }))
    },
    onError: (err) => {
      toast.error(apiErrorMessage(err))
    },
  })
}

/** Imports many accounts with shared group, weight and proxy. */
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
      const { data } = await batchImportSunoAccounts({
        body: {
          accounts: input.accounts.map(toCredentialsInput),
          groupId: input.groupId ?? '',
          weight: input.weight,
          proxyId: input.proxyId ?? '',
        },
        throwOnError: true,
      })
      return data
    },
    onSuccess: async (res) => {
      await queryClient.invalidateQueries({ queryKey: KEY })
      if (res.failed > 0 && res.imported === 0) {
        toast.error(res.errors[0] || t('Something went wrong!'))
        return
      }
      if (res.failed > 0) {
        toast.warning(
          `${t('Imported {{count}} accounts', { count: res.imported })} (${res.failed} failed)`
        )
        return
      }
      toast.success(t('Imported {{count}} accounts', { count: res.imported }))
    },
    onError: (err) => {
      toast.error(apiErrorMessage(err))
    },
  })
}

/** Starts an MCP authorization flow on the server. */
export function useStartMcpAuth() {
  return useMutation({
    mutationFn: async (): Promise<McpAuthFlow> => {
      const { data } = await startMcpAuth({ throwOnError: true })
      return {
        flowId: data.flowId,
        authUrl: data.authUrl,
        state: data.state,
      }
    },
    onError: (err) => {
      toast.error(apiErrorMessage(err))
    },
  })
}

/** Fetches live billing info (credits, downloads, models) from Suno. */
export function useRefreshBilling() {
  const queryClient = useQueryClient()
  return useMutation({
    mutationFn: async (id: string) => {
      const { data } = await refreshSunoAccountBilling({
        path: { id },
        body: {},
        throwOnError: true,
      })
      return toAccount(data)
    },
    onSuccess: () => queryClient.invalidateQueries({ queryKey: KEY }),
    onError: (err) => {
      toast.error(apiErrorMessage(err))
    },
  })
}

/** The managed proxies an account can use (the proxies page owns them). */
export function useProxies() {
  const { data } = useQuery({
    queryKey: ['proxies'],
    queryFn: async () => {
      const { data } = await listSunoProxies({ throwOnError: true })
      return data.proxies ?? []
    },
    select: (proxies) =>
      proxies.map((p) => ({
        id: p.id,
        name: p.name,
        display: p.display,
      })),
  })
  return data ?? []
}

export type AccountTestGenerateInput = {
  id: string
  model?: string
  description: string
  title?: string
  style?: string
  lyrics?: string
  instrumental: boolean
}

export type AccountTestStreamEvent = {
  stage: 'auth' | 'captcha' | 'submitting' | 'polling' | 'complete' | 'error' | string
  message: string
  elapsedMs: number
  requestId: string
  clipId: string
  status: string
  title: string
  model: string
  style: string
  lyrics: string
  songUrl: string
  coverImageUrl: string
  duration: number | null
  error: string
}

/**
 * Streams a live end-to-end generation test against one account over Kratos v3
 * SSE (`POST /api/admin/suno/accounts/{id}/test-generate/stream`).
 */
export async function streamAccountTestGenerate(
  input: AccountTestGenerateInput,
  onEvent: (ev: AccountTestStreamEvent) => void,
  signal?: AbortSignal
): Promise<void> {
  const res = await fetch(
    `/api/admin/suno/accounts/${encodeURIComponent(input.id)}/test-generate/stream`,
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
        description: input.description,
        title: input.title || '',
        style: input.style || '',
        lyrics: input.lyrics || '',
        instrumental: input.instrumental,
      }),
      signal,
    }
  )

  if (!res.ok) {
    let msg = `HTTP ${res.status}`
    try {
      const body = (await res.json()) as { message?: string; error?: string }
      msg = body.message || body.error || msg
    } catch {
      // keep HTTP status fallback
    }
    throw new Error(msg)
  }

  const reader = res.body?.getReader()
  if (!reader) {
    throw new Error('Streaming response body unavailable')
  }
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
      onEvent({
        stage: String(parsed.stage ?? ''),
        message: String(parsed.message ?? ''),
        elapsedMs: Number(parsed.elapsedMs ?? parsed.elapsed_ms ?? 0),
        requestId: String(parsed.requestId ?? parsed.request_id ?? ''),
        clipId: String(parsed.clipId ?? parsed.clip_id ?? ''),
        status: String(parsed.status ?? ''),
        title: String(parsed.title ?? ''),
        model: String(parsed.model ?? ''),
        style: String(parsed.style ?? ''),
        lyrics: String(parsed.lyrics ?? ''),
        songUrl: String(parsed.songUrl ?? parsed.song_url ?? ''),
        coverImageUrl: String(
          parsed.coverImageUrl ?? parsed.cover_image_url ?? ''
        ),
        duration:
          parsed.hasDuration || parsed.has_duration
            ? Number(parsed.duration ?? 0)
            : null,
        error: String(parsed.error ?? ''),
      })
    } catch {
      // ignore malformed SSE comment/heartbeat frames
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
    if (buffer.trim()) {
      dispatchFrame(buffer)
    }
  } finally {
    reader.releaseLock()
  }
}

export type AccountTestGenerateResult = {
  clipId: string
  status: string
  createdAt: string
  latencyMs: number
}

type AccountTestClip = {
  id: string
  title: string
  status: string
  createdAt: string
  songUrl: string
  coverImageUrl: string
  error: string
  model: string
  style: string
  lyrics: string
  duration: number | null
  latencyMs: number
}

/** Submits a live /v0/audio test generation against one upstream account. */
export function useTestAccountGenerate() {
  return useMutation({
    mutationFn: async (
      input: AccountTestGenerateInput
    ): Promise<AccountTestGenerateResult> => {
      const { data } = await testSunoAccountGenerate({
        path: { id: input.id },
        body: {
          model: input.model || undefined,
          description: input.description,
          title: input.title || undefined,
          style: input.style || undefined,
          lyrics: input.lyrics || undefined,
          instrumental: input.instrumental,
        },
        throwOnError: true,
      })
      return {
        clipId: data.clipId,
        status: data.status,
        createdAt: data.createdAt,
        latencyMs: Number(data.latencyMs || 0),
      }
    },
    onError: (err) => {
      toast.error(apiErrorMessage(err))
    },
  })
}

const ACTIVE_CLIP_STATUSES = new Set(['submitted', 'queued', 'streaming'])

/** Polls GET /v0/audio/{clipId} for a live account test clip while in flight. */
export function useAccountTestClip(
  accountId: string,
  clipId: string | null,
  enabled: boolean
) {
  return useQuery({
    queryKey: ['account-test-clip', accountId, clipId],
    enabled: enabled && Boolean(clipId),
    queryFn: async (): Promise<AccountTestClip> => {
      const { data } = await getSunoAccountTestClip({
        path: { id: accountId, clipId: clipId ?? '' },
        throwOnError: true,
      })
      return {
        id: data.id,
        title: data.title,
        status: data.status,
        createdAt: data.createdAt,
        songUrl: data.songUrl,
        coverImageUrl: data.coverImageUrl,
        error: data.error,
        model: data.model,
        style: data.style,
        lyrics: data.lyrics,
        duration: data.hasDuration ? data.duration : null,
        latencyMs: Number(data.latencyMs || 0),
      }
    },
    refetchInterval: (query) => {
      const st = query.state.data?.status
      if (!st || ACTIVE_CLIP_STATUSES.has(st)) {
        return 3_000
      }
      return false
    },
  })
}
