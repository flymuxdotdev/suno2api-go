import type { Group } from './types'

/*
 * The mock's groups, shared by the groups, accounts and API keys mocks so
 * all three pages agree. No imports from other features, so any mock may
 * use it. Remove with the switch to the API.
 */

/** Model aliases a group can allow (the Suno catalogue). */
export const SUNO_MODELS = [
  'suno-v5.5-turbo',
  'suno-v5',
  'suno-v4.5-plus',
  'suno-v4.5-all',
  'suno-v4.5',
  'suno-v4',
]

const DAY = 86_400_000
const now = Date.now()

const groups: Group[] = [
  {
    id: 'g_1',
    name: 'Default',
    description: 'Pro and trial accounts for general traffic',
    dispatch: 'inherit',
    priorityOrder: 'inherit',
    models: [],
    createdAt: new Date(now - 90 * DAY).toISOString(),
  },
  {
    id: 'g_2',
    name: 'Premium',
    description: 'Premier accounts, newest models',
    dispatch: 'balanced',
    priorityOrder: 'inherit',
    models: ['suno-v5.5-turbo', 'suno-v5'],
    createdAt: new Date(now - 60 * DAY).toISOString(),
  },
  {
    id: 'g_3',
    name: 'Partner',
    description: 'Reserved for partner API keys',
    dispatch: 'priority',
    priorityOrder: 'high',
    models: [],
    createdAt: new Date(now - 30 * DAY).toISOString(),
  },
]

/** The group with this id, as mock accounts and keys store it ({id, name}). */
export function groupRef(id: string | null) {
  const g = groups.find((x) => x.id === id)
  return g ? { id: g.id, name: g.name } : null
}
