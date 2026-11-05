import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { ListFilter, Plus, Trash2, X } from 'lucide-react'
import { useEffect, useState } from 'react'
import { Card, Confirm, usePageTitle } from '../components/ui'
import { api } from '../lib/api'
import { count } from '../lib/format'
import { deviceName, type Device, type DeviceGroup, type GroupRule } from '../lib/types'

const FIELDS: [string, string][] = [
  ['name', 'Name'], ['host', 'Address'], ['location', 'Location'], ['vendor', 'Vendor'], ['type', 'Type'],
  ['system', 'System description'], ['profile', 'Profile'], ['site', 'Collector site'], ['status', 'Status'], ['notes', 'Notes'],
]
const OPS: [string, string][] = [
  ['contains', 'contains'], ['not_contains', "doesn't contain"], ['starts', 'starts with'], ['ends', 'ends with'],
  ['equals', 'is'], ['not_equals', "isn't"], ['regex', 'matches pattern'],
]
const FIELD_LABEL = Object.fromEntries(FIELDS)
const OP_LABEL = Object.fromEntries(OPS)
const NEW_RULE: GroupRule = { field: 'name', op: 'starts', value: '' }

/** "Name starts with igw-, and Location contains Kukes", for the list of groups. */
export function describeRules(rules: GroupRule[], matchAny: boolean) {
  return rules.map(r => `${FIELD_LABEL[r.field] ?? r.field} ${OP_LABEL[r.op] ?? r.op} ${r.value}`).join(matchAny ? ', or ' : ', and ')
}

// The devices the rules pick right now, asked for a moment after the last change.
function usePreview(rules: GroupRule[], matchAny: boolean, enabled: boolean) {
  const body = JSON.stringify({ rules, match_any: matchAny })
  const [settled, setSettled] = useState(body)
  useEffect(() => {
    const timer = window.setTimeout(() => setSettled(body), 350)
    return () => window.clearTimeout(timer)
  }, [body])
  const ready = enabled && rules.length > 0 && rules.every(r => r.value.trim() || r.op === 'equals' || r.op === 'not_equals')
  return useQuery({
    queryKey: ['group-preview', settled],
    queryFn: () => api.post<{ devices: string[] }>('/groups/preview', JSON.parse(settled)),
    enabled: ready && settled === body,
    retry: false,
  })
}

function GroupForm({ start, devices, onDone }: { start: DeviceGroup | null; devices: Device[]; onDone: () => void }) {
  const queryClient = useQueryClient()
  const [name, setName] = useState(start?.name ?? '')
  const [byRules, setByRules] = useState(!!start?.rules.length)
  const [rules, setRules] = useState<GroupRule[]>(start?.rules.length ? start.rules : [NEW_RULE])
  const [matchAny, setMatchAny] = useState(start?.match_any ?? false)
  const [members, setMembers] = useState<string[]>(start && !start.rules.length ? start.devices : [])
  const [filter, setFilter] = useState('')
  const preview = usePreview(rules, matchAny, byRules)
  const save = useMutation({
    mutationFn: () => {
      const body = byRules ? { name, rules, match_any: matchAny } : { name, devices: members }
      return start ? api.put(`/groups/${start.id}`, body) : api.post('/groups', body)
    },
    onSuccess: () => { queryClient.invalidateQueries({ queryKey: ['groups'] }); onDone() },
  })
  const setRule = (i: number, patch: Partial<GroupRule>) => setRules(rules.map((r, j) => (j === i ? { ...r, ...patch } : r)))
  const names = new Map(devices.map(d => [d.id, deviceName(d)]))
  const matched = preview.data?.devices ?? []
  const shown = devices.filter(d => !filter || deviceName(d).toLowerCase().includes(filter.toLowerCase()) || d.host.includes(filter))
  return (
    <Card className="s12" title={start ? `Edit ${start.name}` : 'Add group'}>
      <form className="form" onSubmit={e => { e.preventDefault(); save.mutate() }}>
        {save.isError && <div className="flash" role="alert">{save.error.message}</div>}
        <label className="field">Name<input className="input" required maxLength={128} value={name} onChange={e => setName(e.target.value)} /></label>
        <div className="segmented" role="group" aria-label="How devices are chosen">
          <button type="button" aria-pressed={!byRules} onClick={() => setByRules(false)}>Choose devices by hand</button>
          <button type="button" aria-pressed={byRules} onClick={() => setByRules(true)}><ListFilter size={14} aria-hidden="true" /> By rules</button>
        </div>

        {byRules ? (
          <div className="group-rules">
            <p className="dim">Devices that match join by themselves, within a minute, as they're added, renamed or moved, and leave when they stop matching.</p>
            <label className="group-match">Devices must match
              <select className="input compact" value={matchAny ? 'any' : 'all'} onChange={e => setMatchAny(e.target.value === 'any')}>
                <option value="all">every rule</option><option value="any">any rule</option>
              </select>
            </label>
            {rules.map((r, i) => (
              <div className="group-rule" key={i}>
                <select className="input" aria-label={`Rule ${i + 1}: what it looks at`} value={r.field} onChange={e => setRule(i, { field: e.target.value })}>
                  {FIELDS.map(([key, label]) => <option key={key} value={key}>{label}</option>)}
                </select>
                <select className="input" aria-label={`Rule ${i + 1}: how it compares`} value={r.op} onChange={e => setRule(i, { op: e.target.value })}>
                  {OPS.map(([key, label]) => <option key={key} value={key}>{label}</option>)}
                </select>
                <input className="input" aria-label={`Rule ${i + 1}: value`} maxLength={200} value={r.value} placeholder={r.op === 'regex' ? '^igw-(anix|morin)' : r.field === 'vendor' ? 'MikroTik' : 'igw-'} onChange={e => setRule(i, { value: e.target.value })} />
                <button type="button" className="btn small" aria-label={`Remove rule ${i + 1}`} disabled={rules.length === 1} onClick={() => setRules(rules.filter((_, j) => j !== i))}><X size={14} aria-hidden="true" /></button>
              </div>
            ))}
            <button type="button" className="btn small" disabled={rules.length >= 20} onClick={() => setRules([...rules, NEW_RULE])}><Plus size={14} aria-hidden="true" /> Add rule</button>
            <div className="group-preview" role="status">
              {preview.isError && <span className="text-critical">{preview.error.message}</span>}
              {preview.isFetching && <span className="dim">Checking…</span>}
              {preview.data && !preview.isFetching && (
                <>
                  <strong>{matched.length === 0 ? 'No device matches yet' : `${count(matched.length)} ${matched.length === 1 ? 'device matches' : 'devices match'} now`}</strong>
                  {matched.length > 0 && <span className="group-preview-list">{matched.slice(0, 30).map(id => <span key={id} className="chip">{names.get(id) ?? id}</span>)}{matched.length > 30 && <span className="dim">and {count(matched.length - 30)} more</span>}</span>}
                </>
              )}
            </div>
          </div>
        ) : (
          <fieldset className="checks">
            <legend>Devices <small className="dim">{count(members.length)} chosen</small></legend>
            <input className="input compact group-find" type="search" placeholder="Find a device" aria-label="Find a device" value={filter} onChange={e => setFilter(e.target.value)} />
            {shown.map(d => (
              <label className="check" key={d.id} style={{ fontWeight: 400 }}>
                <input type="checkbox" checked={members.includes(d.id)} onChange={e => setMembers(m => (e.target.checked ? [...m, d.id] : m.filter(x => x !== d.id)))} />
                {deviceName(d)}
              </label>
            ))}
          </fieldset>
        )}
        <div className="form-actions">
          <button className="btn primary" disabled={save.isPending}>{start ? 'Save group' : 'Add group'}</button>
          <button type="button" className="btn" onClick={onDone}>Cancel</button>
        </div>
      </form>
    </Card>
  )
}

export function Groups() {
  usePageTitle('Device groups')
  const queryClient = useQueryClient()
  const groups = useQuery({ queryKey: ['groups'], queryFn: () => api.get<DeviceGroup[]>('/groups') })
  const devices = useQuery({ queryKey: ['devices'], queryFn: () => api.get<Device[]>('/devices') })
  const [editing, setEditing] = useState<DeviceGroup | 'new' | null>(null)
  const [deleting, setDeleting] = useState<DeviceGroup | null>(null)
  const remove = useMutation({ mutationFn: (g: DeviceGroup) => api.delete(`/groups/${g.id}`), onSuccess: () => { setDeleting(null); queryClient.invalidateQueries({ queryKey: ['groups'] }) }, onError: () => setDeleting(null) })
  return (
    <>
      <div className="head">
        <h1>Device groups<span className="sub">Groups limit what a user sees, and choose devices for maintenance and alert checkers. Pick devices by hand, or by rules that keep the group up to date.</span></h1>
        {!editing && <button type="button" className="btn primary" onClick={() => setEditing('new')}><Plus size={15} aria-hidden="true" /> Add group</button>}
      </div>
      <div className="grid">
        {editing && devices.data && <GroupForm key={editing === 'new' ? 'new' : editing.id} start={editing === 'new' ? null : editing} devices={devices.data} onDone={() => setEditing(null)} />}
        <section className="card s12">
          {groups.data?.length === 0 && <p className="dim">No groups yet.</p>}
          {!!groups.data?.length && (
            <div className="tbl"><table>
              <thead><tr><th>Group</th><th>Chosen</th><th className="num">Devices</th><th /></tr></thead>
              <tbody>{groups.data.map(g => (
                <tr key={g.id}>
                  <td><strong>{g.name}</strong></td>
                  <td>{g.rules.length ? <span title="Kept up to date by its rules"><ListFilter size={13} aria-hidden="true" /> {describeRules(g.rules, g.match_any)}</span> : <span className="dim">By hand</span>}</td>
                  <td className="num">{count(g.devices.length)}</td>
                  <td className="num"><div className="actions" style={{ justifyContent: 'flex-end' }}>
                    <button className="btn small" onClick={() => setEditing(g)}>Edit</button>
                    <button className="btn small danger" aria-label={`Delete ${g.name}`} onClick={() => setDeleting(g)}><Trash2 size={14} aria-hidden="true" /></button>
                  </div></td>
                </tr>
              ))}</tbody>
            </table></div>
          )}
        </section>
      </div>
      <Confirm open={!!deleting} title={`Delete ${deleting?.name}?`} body="Users limited to this group lose access to its devices." confirm="Delete group" busy={remove.isPending} onConfirm={() => deleting && remove.mutate(deleting)} onCancel={() => setDeleting(null)} />
    </>
  )
}
