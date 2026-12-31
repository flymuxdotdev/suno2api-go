/**
 * The account settings every add flow asks for after the credentials:
 * group, weight (load factor), max concurrency and proxy.
 */
export type AccountSettings = {
  /** A group id, or NO_GROUP. */
  groupId: string
  weight: string
  /** Maximum concurrent generation tasks (0 = unlimited). */
  maxConcurrency: string
  /** A managed proxy id, or DIRECT. */
  proxyId: string
}

export const NO_GROUP = '__none__'
export const DIRECT = '__direct__'
export const MAX_INT32 = 2_147_483_647

export const DEFAULT_SETTINGS: AccountSettings = {
  groupId: NO_GROUP,
  weight: '1',
  maxConcurrency: '5',
  proxyId: DIRECT,
}

/** The settings as the import calls take them; null when weight or max concurrency is bad. */
export function settingsInput(settings: AccountSettings) {
  if (settings.weight.trim() === '' || settings.maxConcurrency.trim() === '')
    return null
  const weight = Number(settings.weight)
  const maxConcurrency = Number(settings.maxConcurrency)
  if (!Number.isInteger(weight) || weight < 1 || weight > MAX_INT32) return null
  if (
    !Number.isInteger(maxConcurrency) ||
    maxConcurrency < 0 ||
    maxConcurrency > MAX_INT32
  )
    return null
  return {
    groupId: settings.groupId === NO_GROUP ? null : settings.groupId,
    weight,
    maxConcurrency,
    proxyId: settings.proxyId === DIRECT ? null : settings.proxyId,
  }
}
