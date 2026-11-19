import { keepPreviousData, useQuery } from '@tanstack/react-query'
import { mockDashboard } from './data/mock'
import type { DashboardRange } from './data/types'

/** How often the dashboard refetches while it is open. */
const REFRESH_MS = 30_000

/**
 * The dashboard stats for a time range. Served by the mock until the backend
 * has a usage endpoint; swap the queryFn for the generated client then.
 */
export function useDashboardStats(range: DashboardRange) {
  return useQuery({
    queryKey: ['dashboard', range],
    queryFn: async () => {
      await new Promise((resolve) => setTimeout(resolve, 250))
      return mockDashboard(range)
    },
    placeholderData: keepPreviousData,
    refetchInterval: REFRESH_MS,
    staleTime: REFRESH_MS / 2,
  })
}
