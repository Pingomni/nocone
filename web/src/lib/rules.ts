import type { GroupRule } from './types'

export const RULE_FIELDS: [string, string][] = [
  ['name', 'Name'], ['host', 'Address'], ['location', 'Location'], ['vendor', 'Vendor'], ['type', 'Type'],
  ['system', 'System description'], ['profile', 'Profile'], ['site', 'Collector site'], ['status', 'Status'], ['notes', 'Notes'],
]
export const RULE_OPS: [string, string][] = [
  ['contains', 'contains'], ['not_contains', "doesn't contain"], ['starts', 'starts with'], ['ends', 'ends with'],
  ['equals', 'is'], ['not_equals', "isn't"], ['regex', 'matches pattern'], ['in_subnet', 'is in subnet'],
]
export const NEW_RULE: GroupRule = { field: 'name', op: 'starts', value: '' }

/** Whether every condition has what it needs to be checked. */
export const rulesReady = (rules: GroupRule[]) => rules.length > 0 && rules.every(r => r.value.trim() || r.op === 'equals' || r.op === 'not_equals')
