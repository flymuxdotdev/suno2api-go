import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'
import { mockAccounts, updateMockAccounts } from '@/features/accounts/data/mock'
import { mockKeys, updateMockKeys } from '@/features/api-keys/data/mock'
import {
  addMockGroup,
  deleteMockGroups,
  editMockGroup,
  mockGroups,
} from './data/store'
import type { GroupInput, GroupWithCounts } from './data/types'

const KEY = ['groups']
const delay = (ms: number) => new Promise((r) => setTimeout(r, ms))

/** Every group with how many accounts and keys reference it. */
function withCounts(): GroupWithCounts[] {
  const accounts = new Map<string, number>()
  for (const a of mockAccounts())
    if (a.group) accounts.set(a.group.id, (accounts.get(a.group.id) ?? 0) + 1)
  const keys = new Map<string, number>()
  for (const k of mockKeys())
    if (k.group) keys.set(k.group.id, (keys.get(k.group.id) ?? 0) + 1)
  return mockGroups().map((g) => ({
    ...g,
    accountCount: accounts.get(g.id) ?? 0,
    keyCount: keys.get(g.id) ?? 0,
  }))
}

/**
 * Every group. Served by the mock until the backend has a groups endpoint;
 * the page filters it in the browser for now.
 */
export function useGroups() {
  return useQuery({
    queryKey: KEY,
    queryFn: async () => {
      await delay(200)
      return withCounts()
    },
  })
}

/** The groups as choices for the accounts and API key forms. */
export function useGroupOptions() {
  const { data } = useQuery({
    queryKey: KEY,
    queryFn: async () => {
      await delay(200)
      return withCounts()
    },
    select: (groups) => groups.map((g) => ({ id: g.id, name: g.name })),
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
      await delay(300)
      return addMockGroup(input)
    },
    onSuccess: async (group) => {
      await invalidate()
      toast.success(t('Group {{name}} created', { name: group.name }))
    },
  })
}

/** Saves a group; a rename reaches every account and key in it. */
export function useUpdateGroup() {
  const { t } = useTranslation()
  const invalidate = useInvalidateAll()
  return useMutation({
    mutationFn: async ({ id, input }: { id: string; input: GroupInput }) => {
      await delay(300)
      editMockGroup(id, input)
      const ref = { id, name: input.name }
      updateMockAccounts(
        mockAccounts()
          .filter((a) => a.group?.id === id)
          .map((a) => a.id),
        (a) => ({ ...a, group: ref })
      )
      updateMockKeys(
        mockKeys()
          .filter((k) => k.group?.id === id)
          .map((k) => k.id),
        (k) => ({ ...k, group: ref })
      )
    },
    onSuccess: async () => {
      await invalidate()
      toast.success(t('Group saved'))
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
      await delay(300)
      const wanted = new Set(ids)
      updateMockAccounts(
        mockAccounts()
          .filter((a) => a.group && wanted.has(a.group.id))
          .map((a) => a.id),
        (a) => ({ ...a, group: null })
      )
      updateMockKeys(
        mockKeys()
          .filter((k) => k.group && wanted.has(k.group.id))
          .map((k) => k.id),
        (k) => ({ ...k, group: null })
      )
      deleteMockGroups(ids)
      return ids.length
    },
    onSuccess: async (count) => {
      await invalidate()
      toast.success(t('Deleted {{count}} groups', { count }))
    },
  })
}
