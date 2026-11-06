import { Plus, X } from 'lucide-react'
import { useQuery } from '@tanstack/react-query'
import { api } from '../lib/api'
import { NEW_RULE, RULE_FIELDS, RULE_OPS } from '../lib/rules'
import type { DeviceField, GroupRule } from '../lib/types'

/** Conditions on devices, as device groups and setup rules use them. */
export function RuleEditor({ rules, matchAny, onRules, onMatchAny }: { rules: GroupRule[]; matchAny: boolean; onRules: (r: GroupRule[]) => void; onMatchAny: (any: boolean) => void }) {
  const setRule = (i: number, patch: Partial<GroupRule>) => onRules(rules.map((r, j) => (j === i ? { ...r, ...patch } : r)))
  const fields = useQuery({ queryKey: ['device-fields'], queryFn: () => api.get<DeviceField[]>('/device-fields') })
  return (
    <>
      <label className="group-match">Devices must match
        <select className="input compact" value={matchAny ? 'any' : 'all'} onChange={e => onMatchAny(e.target.value === 'any')}>
          <option value="all">every rule</option><option value="any">any rule</option>
        </select>
      </label>
      {rules.map((r, i) => (
        <div className="group-rule" key={i}>
          <select className="input" aria-label={`Rule ${i + 1}: what it looks at`} value={r.field} onChange={e => setRule(i, { field: e.target.value })}>
            {RULE_FIELDS.map(([key, label]) => <option key={key} value={key}>{label}</option>)}
            {!!fields.data?.length && <optgroup label="Your fields">{fields.data.map(f => <option key={f.id} value={`field:${f.id}`}>{f.name}</option>)}</optgroup>}
          </select>
          <select className="input" aria-label={`Rule ${i + 1}: how it compares`} value={r.op} onChange={e => setRule(i, e.target.value === 'in_subnet' ? { op: e.target.value, field: 'host' } : { op: e.target.value })}>
            {RULE_OPS.filter(([key]) => key !== 'in_subnet' || r.field === 'host').map(([key, label]) => <option key={key} value={key}>{label}</option>)}
          </select>
          <input className="input" aria-label={`Rule ${i + 1}: value`} maxLength={200} value={r.value} placeholder={r.op === 'regex' ? '^igw-(anix|morin)' : r.op === 'in_subnet' ? '10.0.0.0/24' : r.field === 'vendor' ? 'MikroTik' : 'igw-'} onChange={e => setRule(i, { value: e.target.value })} />
          <button type="button" className="btn small" aria-label={`Remove rule ${i + 1}`} disabled={rules.length === 1} onClick={() => onRules(rules.filter((_, j) => j !== i))}><X size={14} aria-hidden="true" /></button>
        </div>
      ))}
      <button type="button" className="btn small" disabled={rules.length >= 20} onClick={() => onRules([...rules, NEW_RULE])}><Plus size={14} aria-hidden="true" /> Add rule</button>
    </>
  )
}
