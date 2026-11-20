import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { msg } from '@/i18n/msg'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'
import {
  createMockKey,
  editMockKey,
  mockKeys,
  rotateMockKey,
  updateMockKeys,
} from './data/mock'
import type { ApiKeyInput, IssuedKey } from './data/types'

const KEY = ['api-keys']
const delay = (ms: number) => new Promise((r) => setTimeout(r, ms))

/**
 * Every client key. Served by the mock until the backend has a keys
 * endpoint; the page filters, sorts and pages it in the browser for now.
 */
export function useApiKeys() {
  return useQuery({
    queryKey: KEY,
    queryFn: async () => {
      await delay(250)
      return mockKeys()
    },
  })
}

/** Creates a key; the result holds the plaintext key, shown once. */
export function useCreateKey() {
  const queryClient = useQueryClient()
  return useMutation({
    mutationFn: async (input: ApiKeyInput): Promise<IssuedKey> => {
      await delay(400)
      return createMockKey(input)
    },
    onSuccess: () => queryClient.invalidateQueries({ queryKey: KEY }),
  })
}

export function useUpdateKey() {
  const { t } = useTranslation()
  const queryClient = useQueryClient()
  return useMutation({
    mutationFn: async ({ id, input }: { id: string; input: ApiKeyInput }) => {
      await delay(300)
      editMockKey(id, input)
    },
    onSuccess: async () => {
      await queryClient.invalidateQueries({ queryKey: KEY })
      toast.success(t('Key saved'))
    },
  })
}

/** Issues a new secret for a key; the old one stops working at once. */
export function useRotateKey() {
  const queryClient = useQueryClient()
  return useMutation({
    mutationFn: async (id: string): Promise<IssuedKey> => {
      await delay(400)
      const issued = rotateMockKey(id)
      if (!issued) throw new Error('key not found')
      return issued
    },
    onSuccess: () => queryClient.invalidateQueries({ queryKey: KEY }),
  })
}

type KeyAction = 'enable' | 'disable' | 'resetStats' | 'delete'

const KEY_ACTION_LABELS: Record<KeyAction, string> = {
  enable: msg('Enable'),
  disable: msg('Disable'),
  resetStats: msg('Reset stats'),
  delete: msg('Delete'),
}

/** Runs an action on one key or the selection. */
export function useKeyAction() {
  const { t } = useTranslation()
  const queryClient = useQueryClient()
  return useMutation({
    mutationFn: async ({
      action,
      ids,
    }: {
      action: KeyAction
      ids: string[]
    }) => {
      await delay(300)
      updateMockKeys(ids, (k) => {
        switch (action) {
          case 'enable':
            return { ...k, disabled: false }
          case 'disable':
            return { ...k, disabled: true }
          case 'resetStats':
            return {
              ...k,
              totalCalls: 0,
              successfulCalls: 0,
              songs: 0,
              credits: 0,
            }
          case 'delete':
            return null
        }
      })
    },
    onSuccess: async (_, { action, ids }) => {
      await queryClient.invalidateQueries({ queryKey: KEY })
      toast.success(
        `${t(KEY_ACTION_LABELS[action])} · ${t('{{count}} keys', { count: ids.length })}`
      )
    },
  })
}
