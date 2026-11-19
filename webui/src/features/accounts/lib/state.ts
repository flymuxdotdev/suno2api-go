import { msg } from '@/i18n/msg'
import type { SunoAccount } from '../data/types'

/**
 * What an account can do right now, derived from its status, cooldown and
 * billing. The status strip counts and filters by it, and the cards and
 * rows take their colour from it.
 */
export type AccountState =
  | 'available'
  | 'cooldown'
  | 'depleted'
  | 'disabled'
  | 'error'

export function accountState(account: SunoAccount, now: number): AccountState {
  if (account.status === 'disabled') return 'disabled'
  if (account.status === 'error') return 'error'
  if (account.cooldownUntil && Date.parse(account.cooldownUntil) > now)
    return 'cooldown'
  const billing = account.billing
  if (billing && (billing.isPastDue || billing.credits <= 0)) return 'depleted'
  return 'available'
}

type StateStyle = {
  label: string
  /** The status strip's dot and a row's left rail. */
  dot: string
  rail: string
  /** A badge on the card or row. */
  chip: string
  /** The card's ring and tint; empty when healthy. */
  card: string
}

export const STATE_STYLES: Record<AccountState, StateStyle> = {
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

/** The strip's order. */
export const STATES: AccountState[] = [
  'available',
  'cooldown',
  'depleted',
  'disabled',
  'error',
]

export type AccountAction =
  | 'enable'
  | 'disable'
  | 'delete'
  | 'clearCooldown'
  | 'refreshBilling'
  | 'refreshToken'
  | 'resetSuccess'
  | 'resetFailures'

/** The one action a card suggests for its state, as kiro2api does. */
export const SUGGESTED_ACTION: Record<AccountState, AccountAction | null> = {
  available: null,
  cooldown: 'clearCooldown',
  depleted: 'refreshBilling',
  disabled: 'enable',
  error: 'refreshToken',
}

export const ACTION_LABELS: Record<AccountAction, string> = {
  enable: msg('Enable'),
  disable: msg('Disable'),
  delete: msg('Delete'),
  clearCooldown: msg('Clear cooldown'),
  refreshBilling: msg('Refresh credits'),
  refreshToken: msg('Refresh token'),
  resetSuccess: msg('Reset success count'),
  resetFailures: msg('Reset failure count'),
}

/** `studio-12` → `st•••12`, for privacy mode. */
export function maskName(name: string) {
  if (name.length <= 4) return '•'.repeat(name.length)
  return `${name.slice(0, 2)}•••${name.slice(-2)}`
}
