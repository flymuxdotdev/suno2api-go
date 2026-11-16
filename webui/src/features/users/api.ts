import { useCallback } from 'react'
import { useQuery, useQueryClient } from '@tanstack/react-query'
import {
  getMeQueryKey,
  listRolesOptions,
  listUsersQueryKey,
} from '@/client/@tanstack/react-query.gen'
import { useCan } from '@/lib/session'

/** Refetch every users list page (and `me`, in case it was the caller). */
export function useInvalidateUsers() {
  const queryClient = useQueryClient()
  return useCallback(
    () =>
      Promise.all([
        queryClient.invalidateQueries({
          queryKey: [{ _id: listUsersQueryKey()[0]._id }],
        }),
        queryClient.invalidateQueries({ queryKey: getMeQueryKey() }),
      ]),
    [queryClient]
  )
}

/**
 * All roles, for the role filter and the role picker. Listing roles needs
 * `role:read`, so without it this stays disabled and returns no roles.
 */
export function useAssignableRoles() {
  const can = useCan()
  const canReadRoles = can('role:read')
  const { data } = useQuery({
    ...listRolesOptions(),
    enabled: canReadRoles,
    staleTime: 60 * 1000,
  })
  return { canReadRoles, roles: canReadRoles ? (data?.roles ?? []) : [] }
}
