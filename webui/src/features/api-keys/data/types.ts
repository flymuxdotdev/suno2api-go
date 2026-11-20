/**
 * A client API key as the keys page shows it, shaped like the response the
 * backend will serve (kiro2api's client keys, with Suno's usage: tasks,
 * songs and credits rather than tokens). The plaintext key is only ever
 * returned once, on create or rotate.
 */

/** What the key's limit counts: Suno credits spent, or successful calls. */
export type KeyBillingMode = 'credits' | 'calls'

export type ApiKey = {
  id: string
  name: string
  description: string
  /** e.g. sk-…a1b2; the whole key is never sent again. */
  maskedKey: string
  disabled: boolean
  /** Null: the key may use every account. */
  group: { id: string; name: string } | null
  billingMode: KeyBillingMode
  /** Null: no limit. 0 blocks the key. */
  creditLimit: number | null
  callLimit: number | null
  /** Every request let through, failed ones included. */
  totalCalls: number
  /** Finished, billed tasks. */
  successfulCalls: number
  songs: number
  /** Suno credits the key's tasks spent. */
  credits: number
  createdAt: string
  lastUsedAt: string | null
}

/** What the create and edit dialogs send. */
export type ApiKeyInput = {
  name: string
  description: string
  groupId: string | null
  billingMode: KeyBillingMode
  /** The limit for the chosen mode; null for none. */
  limit: number | null
}

/** Returned by create and rotate: the only time the key is shown. */
export type IssuedKey = {
  id: string
  name: string
  key: string
}
