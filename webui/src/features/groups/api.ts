import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import {
  createSunoGroup,
  deleteSunoGroups,
  listSunoGroups,
  updateSunoGroup,
} from '@/client/sdk.gen'
import type { SunoGroup as SunoGroupDto } from '@/client/types.gen'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'
import { apiErrorMessage } from '@/lib/api-error'
import { useCan } from '@/lib/session'
import type { GroupInput, GroupPool, GroupWithCounts } from './data/types'

const KEY = ['groups']
const REFRESH_MS = 30_000

function toGroup(dto: SunoGroupDto): GroupWithCounts {
  return {
    id: dto.id,
    name: dto.name,
    description: dto.description,
    dispatch: dto.dispatch,
    priorityOrder: dto.priorityOrder,
    models: dto.models ?? [],
    allowedTiers: dto.allowedTiers ?? [],
    createdAt: dto.createdAt,
    accountCount: dto.accountCount,
    keyCount: dto.keyCount,
    waitingTasks: dto.waitingTasks ?? 0,
  }
}

async function fetchGroupPool(): Promise<GroupPool> {
  const { data } = await listSunoGroups({ throwOnError: true })
  return {
    groups: (data.groups ?? []).map(toGroup),
    ungroupedWaitingTasks: data.ungroupedWaitingTasks ?? 0,
  }
}

/** Account groups and live unassigned queue depth from the backend. */
export function useGroupPool() {
  return useQuery({
    queryKey: KEY,
    queryFn: fetchGroupPool,
    refetchInterval: REFRESH_MS,
  })
}

/** Every account group from the backend, with account and key counts. */
export function useGroups() {
  return useQuery({
    queryKey: KEY,
    queryFn: fetchGroupPool,
    select: (pool) => pool.groups,
  })
}

/** The groups as choices for the accounts and API key forms. */
export function useGroupOptions() {
  const can = useCan()
  const { data } = useQuery({
    queryKey: KEY,
    queryFn: fetchGroupPool,
    enabled: can('group:read'),
    select: (pool) => pool.groups.map((g) => ({ id: g.id, name: g.name })),
  })
  return data ?? []
}

/** Groups change what the accounts and keys pages show, so refresh all. */
function useInvalidateAll() {
  const queryClient = useQueryClient()
  return () =>
    Promise.all(
      [KEY, ['accounts'], ['api-keys']].map((queryKey) =>
        queryClient.invalidateQueries({ queryKey })
      )
    )
}

export function useCreateGroup() {
  const { t } = useTranslation()
  const invalidate = useInvalidateAll()
  return useMutation({
    mutationFn: async (input: GroupInput) => {
      const { data } = await createSunoGroup({
        body: {
          name: input.name,
          description: input.description,
          dispatch: input.dispatch,
          priorityOrder: input.priorityOrder,
          models: input.models,
          allowedTiers: input.allowedTiers,
        },
        throwOnError: true,
      })
      return toGroup(data)
    },
    onSuccess: async (group) => {
      await invalidate()
      toast.success(t('Group {{name}} created', { name: group.name }))
    },
    onError: (err) => {
      toast.error(apiErrorMessage(err))
    },
  })
}

/** Saves a group; a rename reaches every account and key in it. */
export function useUpdateGroup() {
  const { t } = useTranslation()
  const invalidate = useInvalidateAll()
  return useMutation({
    mutationFn: async ({ id, input }: { id: string; input: GroupInput }) => {
      const { data } = await updateSunoGroup({
        path: { id },
        body: {
          name: input.name,
          description: input.description,
          dispatch: input.dispatch,
          priorityOrder: input.priorityOrder,
          models: input.models,
          allowedTiers: input.allowedTiers,
        },
        throwOnError: true,
      })
      return toGroup(data)
    },
    onSuccess: async () => {
      await invalidate()
      toast.success(t('Group saved'))
    },
    onError: (err) => {
      toast.error(apiErrorMessage(err))
    },
  })
}

/**
 * Deletes groups. Their accounts leave the group and their keys are
 * unbound (so they may use any account again).
 */
export function useDeleteGroups() {
  const { t } = useTranslation()
  const invalidate = useInvalidateAll()
  return useMutation({
    mutationFn: async (ids: string[]) => {
      const { data } = await deleteSunoGroups({
        body: { ids },
        throwOnError: true,
      })
      return data.deleted
    },
    onSuccess: async (count) => {
      await invalidate()
      toast.success(t('Deleted {{count}} groups', { count }))
    },
    onError: (err) => {
      toast.error(apiErrorMessage(err))
    },
  })
}
