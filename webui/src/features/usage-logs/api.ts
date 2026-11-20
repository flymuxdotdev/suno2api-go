import { keepPreviousData, useQuery } from '@tanstack/react-query'
import { mockUsageFacets, mockUsageLogs } from './data/mock'
import type { UsageFilters } from './data/types'

const KEY = ['usage-logs']
const delay = (ms: number) => new Promise((r) => setTimeout(r, ms))

/**
 * The calls matching the filters. Served by the mock until
 * the backend records usage; the page pages through them in the browser
 * for now (the backend will page server-side).
 */
export function useUsageLogs(filters: UsageFilters) {
  return useQuery({
    queryKey: [...KEY, filters],
    queryFn: async () => {
      await delay(250)
      return mockUsageLogs(filters)
    },
    placeholderData: keepPreviousData,
  })
}

/** Models, keys and accounts the filters offer. */
export function useUsageFacets() {
  return useQuery({
    queryKey: [...KEY, 'facets'],
    queryFn: async () => mockUsageFacets(),
    staleTime: Infinity,
  })
}
