import { keepPreviousData, useQuery } from '@tanstack/react-query'
import {
  getSunoUsageClipMedia,
  getSunoUsageFacets,
  listSunoUsageLogs,
} from '@/client/sdk.gen'
import type { SunoUsageLog as SunoUsageLogDto } from '@/client/types.gen'
import type { SunoOperation } from '@/lib/suno'
import type {
  UsageErrorType,
  UsageFilters,
  UsageLog,
  UsageStatus,
} from './data/types'

const KEY = ['usage-logs']

function toUsageLog(dto: SunoUsageLogDto): UsageLog {
  return {
    id: dto.id,
    taskId: dto.taskId || null,
    at: dto.at,
    keyId: dto.keyId,
    keyName: dto.keyName,
    operation: (dto.operation || 'generate') as SunoOperation,
    model: dto.model,
    requestedModel: dto.requestedModel || '',
    endpoint: dto.endpoint,
    status: (dto.status || 'failed') as UsageStatus,
    errorType: (dto.errorType || null) as UsageErrorType | null,
    errorMessage: dto.errorMessage || null,
    accountId: dto.accountId || null,
    accountName: dto.accountName || null,
    attempts: (dto.attempts ?? []).map((a) => ({
      n: a.n,
      accountId: a.accountId,
      accountName: a.accountName,
      outcome: a.outcome as 'success' | UsageErrorType,
      httpStatus: a.hasHttpStatus ? a.httpStatus : null,
      durationMs: Number(a.durationMs || 0),
      error: a.error || null,
    })),
    clips: (dto.clips ?? []).map((c) => ({
      id: c.id,
      title: c.title,
      durationSec: c.hasDurationSec ? c.durationSec : null,
      status: (c.status || 'streaming') as UsageLog['clips'][number]['status'],
      errorStage: c.errorStage || null,
      errorMessage: c.errorMessage || null,
    })),
    requestParams: dto.requestParams
      ? {
          title: dto.requestParams.title || '',
          description: dto.requestParams.description || '',
          style: dto.requestParams.style || '',
          negativeStyle: dto.requestParams.negativeStyle || '',
          lyrics: dto.requestParams.lyrics || '',
          instrumental: dto.requestParams.instrumental ?? null,
          vocalGender: dto.requestParams.vocalGender || '',
          weirdness: dto.requestParams.weirdness ?? null,
          styleInfluence: dto.requestParams.styleInfluence ?? null,
          audioInfluence: dto.requestParams.audioInfluence ?? null,
          variety: dto.requestParams.variety ?? null,
          duration: dto.requestParams.duration ?? null,
          voiceId: dto.requestParams.voiceId || '',
          maxMode: dto.requestParams.maxMode ?? null,
        }
      : null,
    credits: dto.credits,
    durationMs: Number(dto.durationMs || 0),
    clientIp: dto.clientIp,
    userAgent: dto.userAgent,
  }
}

type UsageLogsPage = {
  logs: UsageLog[]
  total: number
}

/** Gateway request logs matching the filters from the backend. */
export function useUsageLogs(
  filters: UsageFilters,
  page: { index: number; size: number }
) {
  return useQuery({
    queryKey: [...KEY, filters, page.index, page.size],
    queryFn: async (): Promise<UsageLogsPage> => {
      const { data } = await listSunoUsageLogs({
        query: {
          range: filters.range,
          q: filters.q || undefined,
          status: filters.status !== 'all' ? filters.status : undefined,
          operation:
            filters.operation !== 'all' ? filters.operation : undefined,
          model: filters.model !== 'all' ? filters.model : undefined,
          keyId: filters.keyId !== 'all' ? filters.keyId : undefined,
          accountId:
            filters.accountId !== 'all' ? filters.accountId : undefined,
          failoverOnly: filters.failoverOnly || undefined,
          limit: page.size,
          offset: page.index * page.size,
        },
        throwOnError: true,
      })
      const logs = (data.logs ?? []).map(toUsageLog)
      const parsedTotal = Number(data.total || 0)
      return {
        logs,
        total: Number.isFinite(parsedTotal) ? parsedTotal : logs.length,
      }
    },
    placeholderData: keepPreviousData,
  })
}

/** Models, keys and accounts the filters offer. */
export function useUsageFacets() {
  return useQuery({
    queryKey: [...KEY, 'facets'],
    queryFn: async () => {
      const { data } = await getSunoUsageFacets({ throwOnError: true })
      return {
        models: data.models ?? [],
        keys: (data.keys ?? []).map((k) => ({ id: k.id, name: k.name })),
        accounts: (data.accounts ?? []).map((a) => ({
          id: a.id,
          name: a.name,
        })),
      }
    },
    staleTime: 60_000,
  })
}

/** On-demand presigned playback/cover URLs and latest error detail for a clip. */
export function useUsageClipMedia(clipId: string | null) {
  return useQuery({
    queryKey: [...KEY, 'clip-media', clipId],
    enabled: Boolean(clipId),
    queryFn: async () => {
      const { data } = await getSunoUsageClipMedia({
        path: { clipId: clipId! },
        throwOnError: true,
      })
      return data
    },
    staleTime: 10 * 60_000,
    retry: false,
  })
}
