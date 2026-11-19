/**
 * The account settings every add flow asks for after the credentials:
 * group, weight (load factor) and proxy.
 */
export type AccountSettings = {
  /** A group id, or NO_GROUP. */
  groupId: string
  weight: string
  /** A managed proxy id, or DIRECT. */
  proxyId: string
}

export const NO_GROUP = '__none__'
export const DIRECT = '__direct__'

export const DEFAULT_SETTINGS: AccountSettings = {
  groupId: NO_GROUP,
  weight: '1',
  proxyId: DIRECT,
}

/** The settings as the import calls take them; null when the weight is bad. */
export function settingsInput(settings: AccountSettings) {
  const weight = Number(settings.weight)
  if (!Number.isInteger(weight) || weight < 1) return null
  return {
    groupId: settings.groupId === NO_GROUP ? null : settings.groupId,
    weight,
    proxyId: settings.proxyId === DIRECT ? null : settings.proxyId,
  }
}
