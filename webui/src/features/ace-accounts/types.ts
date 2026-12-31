import { msg } from '@/i18n/msg'

export type AceAccountBilling = {
  credits: number
  refillCredits: number
  refillAt: string | null
  planName: string
  cycle: string
  songCost: number
  uploadsUsedSec: number
  uploadsLimitSec: number
  fetchedAt: string
}

export type AceAccountModel = {
  id: string
  name: string
  free: boolean
  reads: boolean
  lossy: boolean
  isDefault: boolean
}

export type AceAccountTier = 'artist' | 'creator' | 'paid' | 'free'

export type AceAccount = {
  id: string
  name: string
  note: string
  status: string
  statusMessage: string | null
  cooldownUntil: string | null
  cooldownReason: string | null
  tier: string
  billing: AceAccountBilling | null
  billingError: string | null
  priority: number
  weight: number
  group: { id: string; name: string } | null
  proxy: { id: string; name: string; display: string } | null
  tokenExpiresAt: string | null
  lastUsedAt: string | null
  createdAt: string
  successCount: number
  failureCount: number
  refreshFailureCount: number
  position: number
  models: AceAccountModel[]
  modelMapping: Record<string, string>
}

export type AceAccountState =
  | 'available'
  | 'cooldown'
  | 'depleted'
  | 'disabled'
  | 'error'

export const ACE_STATES: AceAccountState[] = [
  'available',
  'cooldown',
  'depleted',
  'disabled',
  'error',
]

export function normalizeAceTier(tier: string): AceAccountTier {
  const t = tier.toLowerCase().trim()
  if (t === 'artist') return 'artist'
  if (t === 'creator') return 'creator'
  if (t === 'free' || t === '') return 'free'
  return 'paid'
}

export function aceAccountState(
  account: AceAccount,
  now: number
): AceAccountState {
  if (account.status === 'disabled') return 'disabled'
  if (account.status === 'error') return 'error'
  if (account.cooldownUntil && Date.parse(account.cooldownUntil) > now) {
    return 'cooldown'
  }
  if (account.billing && account.billing.credits <= 0) {
    return 'depleted'
  }
  return 'available'
}

type AceStateStyle = {
  label: string
  dot: string
  rail: string
  chip: string
  card: string
}

export const ACE_STATE_STYLES: Record<AceAccountState, AceStateStyle> = {
  available: {
    label: msg('Available'),
    dot: 'bg-emerald-500',
    rail: 'border-s-emerald-500',
    chip: 'border-emerald-500/30 bg-emerald-500/10 text-emerald-600 dark:text-emerald-400',
    card: '',
  },
  cooldown: {
    label: msg('Cooling down'),
    dot: 'bg-orange-500',
    rail: 'border-s-orange-500',
    chip: 'border-orange-500/30 bg-orange-500/10 text-orange-600 dark:text-orange-400',
    card: 'ring-1 ring-orange-500/50 bg-linear-to-b from-orange-500/[0.06] to-transparent',
  },
  depleted: {
    label: msg('Out of credits'),
    dot: 'bg-amber-500',
    rail: 'border-s-amber-500',
    chip: 'border-amber-500/30 bg-amber-500/10 text-amber-600 dark:text-amber-400',
    card: 'ring-1 ring-amber-500/50 bg-linear-to-b from-amber-500/[0.06] to-transparent',
  },
  disabled: {
    label: msg('Disabled'),
    dot: 'bg-slate-400',
    rail: 'border-s-slate-400',
    chip: 'border-slate-400/30 bg-slate-400/10 text-muted-foreground',
    card: '',
  },
  error: {
    label: msg('Error'),
    dot: 'bg-red-500',
    rail: 'border-s-red-500',
    chip: 'border-red-500/30 bg-red-500/10 text-red-600 dark:text-red-400',
    card: 'ring-1 ring-red-500/50 bg-linear-to-b from-red-500/[0.06] to-transparent',
  },
}

export type AceAccountAction =
  | 'enable'
  | 'disable'
  | 'delete'
  | 'clearCooldown'
  | 'refreshBilling'
  | 'refreshToken'
  | 'resetSuccess'
  | 'resetFailures'

export const ACE_SUGGESTED_ACTION: Record<
  AceAccountState,
  AceAccountAction | null
> = {
  available: null,
  cooldown: 'clearCooldown',
  depleted: 'refreshBilling',
  disabled: 'enable',
  error: 'refreshToken',
}

export const ACE_ACTION_LABELS: Record<AceAccountAction, string> = {
  enable: msg('Enable'),
  disable: msg('Disable'),
  delete: msg('Delete'),
  clearCooldown: msg('Clear cooldown'),
  refreshBilling: msg('Refresh credits'),
  refreshToken: msg('Refresh token'),
  resetSuccess: msg('Reset success count'),
  resetFailures: msg('Reset failure count'),
}

export function maskAceName(name: string) {
  if (name.length <= 4) return '•'.repeat(name.length)
  return `${name.slice(0, 2)}•••${name.slice(-2)}`
}

export function downloadAceAccounts(accounts: AceAccount[]): number {
  const rows = accounts.map((a) => ({
    id: a.id,
    name: a.name,
    note: a.note,
    tier: a.tier,
    status: a.status,
    priority: a.priority,
    weight: a.weight,
    group: a.group?.name ?? '',
    proxy: a.proxy?.display ?? '',
    credits: a.billing?.credits ?? null,
    models: a.models.map((m) => m.id),
    modelMapping: a.modelMapping,
  }))
  const blob = new Blob([JSON.stringify(rows, null, 2)], {
    type: 'application/json',
  })
  const url = URL.createObjectURL(blob)
  const a = document.createElement('a')
  a.href = url
  a.download = `ace-accounts-${new Date().toISOString().slice(0, 10)}.json`
  document.body.appendChild(a)
  a.click()
  a.remove()
  setTimeout(() => URL.revokeObjectURL(url), 10_000)
  return rows.length
}

export type AceTestClip = {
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

export type AceTestStreamEvent = {
  stage: string
  message: string
  elapsedMs: number
  requestId: string
  clips: AceTestClip[]
  error: string
}

export const ACE_DEFAULT_MODELS: AceAccountModel[] = [
  {
    id: 'acemusic-v1',
    name: 'ACE Music v1',
    free: false,
    reads: false,
    lossy: false,
    isDefault: true,
  },
  {
    id: 'acemusic-v1.1',
    name: 'ACE Music v1.1 Preview',
    free: false,
    reads: true,
    lossy: false,
    isDefault: false,
  },
  {
    id: 'ace-step-1.5-xl',
    name: 'ACE-Step v1.5 XL',
    free: true,
    reads: false,
    lossy: true,
    isDefault: false,
  },
]
