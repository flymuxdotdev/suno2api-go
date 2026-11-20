import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import {
  createSunoApiKey,
  listSunoApiKeys,
  rotateSunoApiKey,
  runSunoApiKeyAction,
  updateSunoApiKey,
} from '@/client/sdk.gen'
import type {
  SunoApiKey as SunoApiKeyDto,
  SunoApiKeyInput as SunoApiKeyInputDto,
} from '@/client/types.gen'
import { msg } from '@/i18n/msg'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'
import { apiErrorMessage } from '@/lib/api-error'
import type { ApiKey, ApiKeyInput, IssuedKey } from './data/types'

const KEY = ['api-keys']

function toApiKey(dto: SunoApiKeyDto): ApiKey {
  return {
    id: dto.id,
    name: dto.name,
    description: dto.description,
    maskedKey: dto.maskedKey,
    disabled: dto.disabled,
    group: dto.group ? { id: dto.group.id, name: dto.group.name } : null,
    billingMode: dto.billingMode,
    creditLimit: dto.hasCreditLimit ? Number(dto.creditLimit) : null,
    callLimit: dto.hasCallLimit ? Number(dto.callLimit) : null,
    totalCalls: Number(dto.totalCalls || 0),
    successfulCalls: Number(dto.successfulCalls || 0),
    songs: Number(dto.songs || 0),
    credits: Number(dto.credits || 0),
    createdAt: dto.createdAt,
    lastUsedAt: dto.lastUsedAt ?? null,
  }
}

function toApiKeyInput(input: ApiKeyInput): SunoApiKeyInputDto {
  return {
    name: input.name,
    description: input.description,
    groupId: input.groupId ?? '',
    billingMode: input.billingMode,
    hasLimit: input.limit !== null,
    limit: input.limit !== null ? String(input.limit) : '0',
  }
}

function useInvalidateAll() {
  const queryClient = useQueryClient()
  return () =>
    Promise.all([
      queryClient.invalidateQueries({ queryKey: KEY }),
      queryClient.invalidateQueries({ queryKey: ['groups'] }),
    ])
}

/** Every client API key from the backend. */
export function useApiKeys() {
  return useQuery({
    queryKey: KEY,
    queryFn: async () => {
      const { data } = await listSunoApiKeys({ throwOnError: true })
      return (data.keys ?? []).map(toApiKey)
    },
  })
}

/** Creates a key; the result holds the plaintext key, shown once. */
export function useCreateKey() {
  const invalidate = useInvalidateAll()
  return useMutation({
    mutationFn: async (input: ApiKeyInput): Promise<IssuedKey> => {
      const { data } = await createSunoApiKey({
        body: { key: toApiKeyInput(input) },
        throwOnError: true,
      })
      return { id: data.id, name: data.name, key: data.key }
    },
    onSuccess: invalidate,
    onError: (err) => {
      toast.error(apiErrorMessage(err))
    },
  })
}

export function useUpdateKey() {
  const { t } = useTranslation()
  const invalidate = useInvalidateAll()
  return useMutation({
    mutationFn: async ({ id, input }: { id: string; input: ApiKeyInput }) => {
      const { data } = await updateSunoApiKey({
        path: { id },
        body: { key: toApiKeyInput(input) },
        throwOnError: true,
      })
      return toApiKey(data)
    },
    onSuccess: async () => {
      await invalidate()
      toast.success(t('Key saved'))
    },
    onError: (err) => {
      toast.error(apiErrorMessage(err))
    },
  })
}

/** Issues a new secret for a key; the old one stops working at once. */
export function useRotateKey() {
  const queryClient = useQueryClient()
  return useMutation({
    mutationFn: async (id: string): Promise<IssuedKey> => {
      const { data } = await rotateSunoApiKey({
        path: { id },
        body: {},
        throwOnError: true,
      })
      return { id: data.id, name: data.name, key: data.key }
    },
    onSuccess: () => queryClient.invalidateQueries({ queryKey: KEY }),
    onError: (err) => {
      toast.error(apiErrorMessage(err))
    },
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
  const invalidate = useInvalidateAll()
  return useMutation({
    mutationFn: async ({
      action,
      ids,
    }: {
      action: KeyAction
      ids: string[]
    }) => {
      const { data } = await runSunoApiKeyAction({
        body: { action, ids },
        throwOnError: true,
      })
      return data.affected
    },
    onSuccess: async (count, { action }) => {
      await invalidate()
      toast.success(
        `${t(KEY_ACTION_LABELS[action])} · ${t('{{count}} keys', { count })}`
      )
    },
    onError: (err) => {
      toast.error(apiErrorMessage(err))
    },
  })
}
