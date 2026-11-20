/**
 * An account group, as kiro2api's: its own entity that accounts join and
 * API keys bind to. A key bound to a group is only scheduled onto that
 * group's accounts, with the group's dispatch policy and models.
 */

/** How the group picks among its accounts; inherit uses the global policy. */
export type GroupDispatch = 'inherit' | 'priority' | 'balanced'

/** Which priority number goes first; inherit uses the global setting. */
export type GroupPriorityOrder = 'inherit' | 'high' | 'low'

export type Group = {
  id: string
  name: string
  description: string
  dispatch: GroupDispatch
  priorityOrder: GroupPriorityOrder
  /** Model aliases its keys may use; empty for every model. */
  models: string[]
  createdAt: string
}

/** A group with how many accounts and keys reference it. */
export type GroupWithCounts = Group & {
  accountCount: number
  keyCount: number
}

export type GroupInput = Omit<Group, 'id' | 'createdAt'>
