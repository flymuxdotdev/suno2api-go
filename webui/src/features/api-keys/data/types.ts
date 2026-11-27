/**
 * A client API key as the keys page shows it. The gateway charges nobody:
 * its counters are statistics and limit nothing. The plaintext key is only
 * ever returned once, on create or rotate.
 */

export type ApiKey = {
  id: string
  name: string
  description: string
  /** e.g. sk-…a1b2; the whole key is never sent again. */
  maskedKey: string
  disabled: boolean
  /** Null: the key may use every account. */
  group: { id: string; name: string } | null
  /** Every request, failed ones included. */
  totalCalls: number
  /** Requests Suno accepted. */
  successfulCalls: number
  songs: number
  createdAt: string
  lastUsedAt: string | null
}

/** What the create and edit dialogs send. */
export type ApiKeyInput = {
  name: string
  description: string
  groupId: string | null
}

/** Returned by create and rotate: the only time the key is shown. */
export type IssuedKey = {
  id: string
  name: string
  key: string
}
