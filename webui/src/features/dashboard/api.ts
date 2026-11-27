import { useQuery } from '@tanstack/react-query'
import { getSunoDashboardStats } from '@/client/sdk.gen'
import type { SunoOperation } from '@/lib/suno'
import type { DashboardRange, DashboardStats } from './data/types'

/** How often the dashboard refetches while it is open. */
const REFRESH_MS = 30_000

/** Dashboard stats for a time range from the backend. */
export function useDashboardStats(
  range: DashboardRange,
  options?: { enabled?: boolean }
) {
  const enabled = options?.enabled ?? true
  return useQuery({
    queryKey: ['dashboard', range],
    enabled,
    queryFn: async (): Promise<DashboardStats> => {
      const { data } = await getSunoDashboardStats({
        query: { range },
        throwOnError: true,
      })
      const summary = data.summary
      const pool = data.pool
      const keys = data.keys
      return {
        range: (data.range || range) as DashboardRange,
        summary: {
          tasks: Number(summary?.tasks || 0),
          failed: Number(summary?.failed || 0),
          songs: Number(summary?.songs || 0),
          songSeconds: Number(summary?.songSeconds || 0),
          credits: Number(summary?.credits || 0),
          p50Seconds: Number(summary?.p50Seconds || 0),
          activeKeys: Number(summary?.activeKeys || 0),
        },
        trend: (data.trend ?? []).map((t) => ({
          ts: t.ts,
          succeeded: Number(t.succeeded || 0),
          failed: Number(t.failed || 0),
          credits: Number(t.credits || 0),
        })),
        models: (data.models ?? []).map((m) => ({
          model: m.model,
          tasks: Number(m.tasks || 0),
          failed: Number(m.failed || 0),
          songs: Number(m.songs || 0),
          credits: Number(m.credits || 0),
        })),
        operations: (data.operations ?? []).map((o) => ({
          operation: (o.operation || 'generate') as SunoOperation,
          tasks: Number(o.tasks || 0),
          failed: Number(o.failed || 0),
        })),
        pool: {
          total: Number(pool?.total || 0),
          active: Number(pool?.active || 0),
          coolingDown: Number(pool?.coolingDown || 0),
          unavailable: Number(pool?.unavailable || 0),
          creditsLeft: Number(pool?.creditsLeft || 0),
        },
        keys: {
          top: (keys?.top ?? []).map((k) => ({
            id: k.id,
            name: k.name,
            tasks: Number(k.tasks || 0),
            failed: Number(k.failed || 0),
            songs: Number(k.songs || 0),
            credits: Number(k.credits || 0),
          })),
          others: keys?.others
            ? {
                count: Number(keys.others.count || 0),
                tasks: Number(keys.others.tasks || 0),
                failed: Number(keys.others.failed || 0),
                songs: Number(keys.others.songs || 0),
                credits: Number(keys.others.credits || 0),
              }
            : null,
        },
      }
    },
    refetchInterval: (query) =>
      enabled && !query.state.error ? REFRESH_MS : false,
    staleTime: REFRESH_MS / 2,
  })
}
