import { AxiosError, AxiosHeaders } from 'axios'
import {
  type QueryClient,
  useMutation,
  useQuery,
  useQueryClient,
} from '@tanstack/react-query'
import {
  batchImportSunoAccounts,
  checkSunoAccountConnectivity,
  fetchSunoAccountModels,
  importSunoAccount,
  listSunoAccounts,
  listSunoProxies,
  probeSunoAccountModels,
  refreshSunoAccountBilling,
  reimportSunoAccountToken,
  reorderSunoAccounts,
  runSunoAccountAction,
  updateSunoAccount,
} from '@/client/sdk.gen'
import type {
  AccountCredentialsInput,
  AccountModel as AccountModelDto,
  SunoAccount as SunoAccountDto,
} from '@/client/types.gen'
import i18n from '@/i18n/config'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'
import { apiErrorMessage } from '@/lib/api-error'
import { useCan } from '@/lib/session'
import type {
  AccountBilling,
  AccountCredentials,
  AccountModel,
  AccountPatch,
  AccountPool,
  SunoAccount,
} from './data/types'
import { ACTION_LABELS, type AccountAction } from './lib/state'

const KEY = ['accounts']
// Groups and proxies show how many accounts each one has.
const RELATED_KEYS = [['groups'], ['proxies']]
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
    authType: dto.authType === 'v0' ? 'v0' : 'oauth',
    baseUrl: dto.baseUrl ?? '',
    status: dto.status,
    statusMessage: dto.statusMessage || null,
    cooldownUntil: dto.cooldownUntil ?? null,
    cooldownReason: dto.cooldownReason || null,
    tier: dto.tier,
    billing: toBilling(dto.billing),
    billingError: dto.billingError || null,
    priority: dto.priority,
    weight: dto.weight,
    maxConcurrency: dto.maxConcurrency,
    activeTasks: dto.activeTasks,
    waitingTasks: dto.waitingTasks,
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
    modelMapping: dto.modelMapping ?? {},
    todayTasks: dto.todayTasks,
    rpm: dto.rpm,
  }
}

/** Refetch the accounts and the lists that count them. */
function invalidateAccounts(queryClient: QueryClient) {
  return Promise.all(
    [KEY, ...RELATED_KEYS].map((queryKey) =>
      queryClient.invalidateQueries({ queryKey })
    )
  )
}

function toAccountModel(m: AccountModelDto): AccountModel {
  return {
    name: m.name,
    mv: m.mv,
    label: m.label,
    description: m.description,
    isDefault: m.isDefault,
  }
}

function toAccountModelInput(m: AccountModel): AccountModelDto {
  return {
    name: m.name,
    mv: m.mv,
    label: m.label,
    description: m.description,
    isDefault: m.isDefault,
  }
}

function toCredentialsInput(
  credentials: AccountCredentials
): AccountCredentialsInput {
  if (credentials.type === 'v0') {
    return {
      authType: 'v0',
      v0BaseUrl: credentials.baseUrl,
      v0ApiKey: credentials.apiKey,
    }
  }
  return {
    authType: 'oauth',
    oauthRefreshToken: credentials.refreshToken,
    oauthSessionId: credentials.sessionId,
  }
}

async function fetchAccountPool(): Promise<AccountPool> {
  const { data } = await listSunoAccounts({ throwOnError: true })
  return {
    accounts: (data.accounts ?? []).map(toAccount),
    poolWaitingTasks: data.poolWaitingTasks ?? 0,
    groupWaitingTasks: data.groupWaitingTasks ?? {},
  }
}

/** The upstream Suno account pool with live queue counts from the backend. */
export function useAccountPool(options?: { enabled?: boolean }) {
  return useQuery({
    queryKey: KEY,
    queryFn: fetchAccountPool,
    refetchInterval: REFRESH_MS,
    enabled: options?.enabled ?? true,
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
      await invalidateAccounts(queryClient)
      if (res.failed > 0 && res.succeeded === 0) {
        toast.error(res.errors[0] || t('Something went wrong!'))
        return
      }
      if (res.failed > 0) {
        toast.warning(
          `${t(ACTION_LABELS[action])} · ${t('{{count}} accounts', { count: res.succeeded })} (${t('{{count}} failed', { count: res.failed })})`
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
          ...(patch.maxConcurrency !== undefined
            ? { maxConcurrency: patch.maxConcurrency }
            : {}),
          groupId: patch.groupId ?? '',
          proxyId: patch.proxyId ?? '',
          models: patch.models.map(toAccountModelInput),
          modelMapping: patch.modelMapping,
          tier: patch.tier ?? '',
          ...(patch.baseUrl !== undefined ? { baseUrl: patch.baseUrl } : {}),
          ...(patch.apiKey !== undefined ? { apiKey: patch.apiKey } : {}),
        },
        throwOnError: true,
      })
      return toAccount(data)
    },
    onSuccess: async () => {
      await invalidateAccounts(queryClient)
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
    onSuccess: async (_account, variables) => {
      await queryClient.invalidateQueries({ queryKey: KEY })
      toast.success(
        variables.credentials.type === 'v0'
          ? t('API key updated')
          : t('Token re-imported')
      )
    },
    onError: (err) => {
      toast.error(apiErrorMessage(err))
    },
  })
}

/** Imports a single account after validating its credentials with Suno or /v0 upstream. */
export function useImportAccount() {
  const { t } = useTranslation()
  const queryClient = useQueryClient()
  return useMutation({
    mutationFn: async (input: {
      credentials: AccountCredentials
      name?: string
      note?: string
      priority?: number
      groupId: string | null
      weight: number
      maxConcurrency: number
      proxyId: string | null
      models: AccountModel[]
      modelMapping: Record<string, string>
    }) => {
      const { data } = await importSunoAccount({
        body: {
          credentials: toCredentialsInput(input.credentials),
          ...(input.name ? { name: input.name } : {}),
          ...(input.note ? { note: input.note } : {}),
          ...(input.priority !== undefined ? { priority: input.priority } : {}),
          groupId: input.groupId ?? '',
          weight: input.weight,
          maxConcurrency: input.maxConcurrency,
          proxyId: input.proxyId ?? '',
          models: input.models.map(toAccountModelInput),
          modelMapping: input.modelMapping,
        },
        throwOnError: true,
      })
      return toAccount(data)
    },
    onSuccess: async (account) => {
      await invalidateAccounts(queryClient)
      toast.success(t('Imported {{name}}', { name: account.name }))
    },
    onError: (err) => {
      toast.error(apiErrorMessage(err))
    },
  })
}

/** Runs a lightweight connectivity check against a v0 API Key account. */
export function useCheckAccountConnectivity() {
  const { t } = useTranslation()
  return useMutation({
    mutationFn: async (id: string) => {
      const { data } = await checkSunoAccountConnectivity({
        path: { id },
        body: {},
        throwOnError: true,
      })
      return data
    },
    onSuccess: (res) => {
      if (res.ok) {
        toast.success(
          t('Upstream reachable ({{ms}} ms)', {
            ms: Number(res.latencyMs || 0),
          })
        )
        return
      }
      toast.error(res.message || t('Upstream connectivity check failed'))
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
      maxConcurrency: number
      proxyId: string | null
      models: AccountModel[]
      modelMapping: Record<string, string>
    }) => {
      const { data } = await batchImportSunoAccounts({
        body: {
          accounts: input.accounts.map(toCredentialsInput),
          groupId: input.groupId ?? '',
          weight: input.weight,
          maxConcurrency: input.maxConcurrency,
          proxyId: input.proxyId ?? '',
          models: input.models.map(toAccountModelInput),
          modelMapping: input.modelMapping,
        },
        throwOnError: true,
      })
      return data
    },
    onSuccess: async (res) => {
      await invalidateAccounts(queryClient)
      if (res.failed > 0 && res.imported === 0) {
        toast.error(res.errors[0] || t('Something went wrong!'))
        return
      }
      if (res.failed > 0) {
        toast.warning(
          `${t('Imported {{count}} accounts', { count: res.imported })} (${t('{{count}} failed', { count: res.failed })})`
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

/** Fetches upstream models with OAuth or API Key credentials before import. */
export function useProbeAccountModels() {
  return useMutation({
    mutationFn: async (input: {
      credentials: AccountCredentials
      proxyId: string | null
    }) => {
      const { data } = await probeSunoAccountModels({
        body: {
          credentials: toCredentialsInput(input.credentials),
          proxyId: input.proxyId ?? '',
        },
        throwOnError: true,
      })
      return {
        name: data.name,
        tier: data.tier,
        models: (data.models ?? []).map(toAccountModel),
      }
    },
    onError: (err) => {
      toast.error(apiErrorMessage(err))
    },
  })
}

/** Fetches live upstream models for an existing account without overwriting DB. */
export function useFetchAccountModels() {
  return useMutation({
    mutationFn: async (id: string) => {
      const { data } = await fetchSunoAccountModels({
        path: { id },
        body: {},
        throwOnError: true,
      })
      return {
        tier: data.tier,
        models: (data.models ?? []).map(toAccountModel),
      }
    },
    onError: (err) => {
      toast.error(apiErrorMessage(err))
    },
  })
}

/** Forces a live token refresh and billing/credits fetch for a single account. */
export async function verifyAccountLive(id: string): Promise<SunoAccount> {
  const { data } = await refreshSunoAccountBilling({
    path: { id },
    body: {},
    throwOnError: true,
  })
  return toAccount(data)
}

/** Deletes one or more accounts and returns the backend action result. */
export async function deleteAccountsBatch(ids: string[]) {
  const { data } = await runSunoAccountAction({
    body: { action: 'delete', ids },
    throwOnError: true,
  })
  return data
}

/** Updates a single account in the local query cache. */
export function patchAccountInCache(
  queryClient: ReturnType<typeof useQueryClient>,
  updated: SunoAccount
) {
  queryClient.setQueryData<AccountPool>(KEY, (prev) =>
    prev
      ? {
          ...prev,
          accounts: prev.accounts.map((item) =>
            item.id === updated.id ? updated : item
          ),
        }
      : prev
  )
}

/** Refreshes the accounts list query cache. */
export function refreshAccountsCache(
  queryClient: ReturnType<typeof useQueryClient>
) {
  return invalidateAccounts(queryClient)
}

/** Fetches live billing info (credits, downloads) from Suno. */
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
    onSuccess: (updated) => {
      patchAccountInCache(queryClient, updated)
      return queryClient.invalidateQueries({ queryKey: KEY })
    },
    onError: (err) => {
      toast.error(apiErrorMessage(err))
    },
  })
}

/** The managed proxies an account can use (the proxies page owns them). */
export function useProxies() {
  const can = useCan()
  const { data } = useQuery({
    queryKey: ['proxies'],
    queryFn: async () => {
      const { data } = await listSunoProxies({ throwOnError: true })
      return data.proxies ?? []
    },
    enabled: can('proxy:read'),
    select: (proxies) =>
      proxies.map((p) => ({
        id: p.id,
        name: p.name,
        display: p.display,
      })),
  })
  return data ?? []
}

type AccountTestGenerateInput = {
  id: string
  model?: string
  description?: string
  title?: string
  style?: string
  negativeStyle?: string
  lyrics?: string
  instrumental: boolean
  vocalGender?: 'm' | 'f'
  weirdness?: number
  styleWeight?: number
}

export type AccountTestClip = {
  id: string
  status: string
  title: string
  model: string
  style: string
  lyrics: string
  songUrl: string
  audioUrl: string
  coverImageUrl: string
  duration: number | null
  error: string
}

export type AccountTestStreamEvent = {
  stage:
    | 'auth'
    | 'captcha'
    | 'submitting'
    | 'polling'
    | 'complete'
    | 'error'
    | string
  message: string
  elapsedMs: number
  requestId: string
  clips: AccountTestClip[]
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
        description: input.description || '',
        title: input.title || '',
        style: input.style || '',
        negativeStyle: input.negativeStyle || '',
        lyrics: input.lyrics || '',
        instrumental: input.instrumental,
        vocalGender: input.vocalGender || '',
        ...(input.weirdness !== undefined
          ? { weirdness: input.weirdness }
          : {}),
        ...(input.styleWeight !== undefined
          ? { styleWeight: input.styleWeight }
          : {}),
      }),
      signal,
    }
  )

  if (!res.ok) {
    // Thrown as the generated client would, so apiErrorMessage and
    // isUnauthorized read the backend's {code, message} body.
    let data: unknown = null
    try {
      data = await res.json()
    } catch {
      // not JSON: the error carries the HTTP status only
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
  if (!reader) {
    throw new Error(i18n.t('Streaming response body unavailable'))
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
      const rawClips = Array.isArray(parsed.clips)
        ? (parsed.clips as Record<string, unknown>[])
        : []
      const clips: AccountTestClip[] = rawClips.map((c) => ({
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
