import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { ListFilter, Plus } from 'lucide-react'
import { useEffect, useState } from 'react'
import { Confirm, usePageTitle } from '../components/ui'
import { Drawer, DrawerDanger } from '../components/Drawer'
import { RuleEditor } from '../components/RuleEditor'
import { NEW_RULE, RULE_FIELDS, RULE_OPS, rulesReady } from '../lib/rules'
import { api } from '../lib/api'
import { count } from '../lib/format'
import { deviceName, type Device, type DeviceField, type DeviceGroup, type GroupRule } from '../lib/types'

const FIELD_LABEL = Object.fromEntries(RULE_FIELDS)
const OP_LABEL = Object.fromEntries(RULE_OPS)

/** "Name starts with igw-, and Location contains Kukes", for the list of groups. Fields of the
 * tenant's own are named from fieldNames. */
export function describeRules(rules: GroupRule[], matchAny: boolean, fieldNames: Record<string, string> = {}) {
  const name = (field: string) => FIELD_LABEL[field] ?? (field.startsWith('field:') ? fieldNames[field.slice(6)] ?? 'A removed field' : field)
  return rules.map(r => `${name(r.field)} ${OP_LABEL[r.op] ?? r.op} ${r.value}`).join(matchAny ? ', or ' : ', and ')
}

// The devices the rules pick right now, asked for a moment after the last change.
function usePreview(rules: GroupRule[], matchAny: boolean, enabled: boolean) {
  const body = JSON.stringify({ rules, match_any: matchAny })
  const [settled, setSettled] = useState(body)
  useEffect(() => {
    const timer = window.setTimeout(() => setSettled(body), 350)
    return () => window.clearTimeout(timer)
  }, [body])
  const ready = enabled && rulesReady(rules)
  return useQuery({
    queryKey: ['group-preview', settled],
    queryFn: () => api.post<{ devices: string[] }>('/groups/preview', JSON.parse(settled)),
    enabled: ready && settled === body,
    retry: false,
  })
}

function GroupForm({ start, devices, onDone, onDelete }: { start: DeviceGroup | null; devices: Device[]; onDone: () => void; onDelete: (g: DeviceGroup) => void }) {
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
  const names = new Map(devices.map(d => [d.id, deviceName(d)]))
  const matched = preview.data?.devices ?? []
  const shown = devices.filter(d => !filter || deviceName(d).toLowerCase().includes(filter.toLowerCase()) || d.host.includes(filter))
  return (
    <Drawer wide open onClose={onDone} onSubmit={() => save.mutate()} title={start ? start.name : 'Add group'}
      sub="Pick devices by hand, or by rules that keep the group up to date."
      footer={<><button className="btn primary" disabled={save.isPending}>{start ? 'Save changes' : 'Add group'}</button><button type="button" className="btn" onClick={onDone}>Cancel</button></>}>
        {save.isError && <div className="flash" role="alert">{save.error.message}</div>}
        <label className="field">Name<input className="input" required maxLength={128} value={name} onChange={e => setName(e.target.value)} /></label>
        <div className="segmented" role="group" aria-label="How devices are chosen">
          <button type="button" aria-pressed={!byRules} onClick={() => setByRules(false)}>Choose devices by hand</button>
          <button type="button" aria-pressed={byRules} onClick={() => setByRules(true)}><ListFilter size={14} aria-hidden="true" /> By rules</button>
        </div>

        {byRules ? (
          <div className="group-rules">
            <p className="dim">Devices that match join by themselves, within a minute, as they're added, renamed or moved, and leave when they stop matching.</p>
            <RuleEditor rules={rules} matchAny={matchAny} onRules={setRules} onMatchAny={setMatchAny} />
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
        {start && <DrawerDanger><button type="button" className="btn danger" onClick={() => onDelete(start)}>Delete group</button></DrawerDanger>}
    </Drawer>
  )
}

export function Groups() {
  usePageTitle('Device groups')
  const queryClient = useQueryClient()
  const groups = useQuery({ queryKey: ['groups'], queryFn: () => api.get<DeviceGroup[]>('/groups') })
  const fieldList = useQuery({ queryKey: ['device-fields'], queryFn: () => api.get<DeviceField[]>('/device-fields') })
  const fieldNames = Object.fromEntries((fieldList.data ?? []).map(f => [f.id, f.name]))
  const devices = useQuery({ queryKey: ['devices'], queryFn: () => api.get<Device[]>('/devices') })
  const [editing, setEditing] = useState<DeviceGroup | 'new' | null>(null)
  const [deleting, setDeleting] = useState<DeviceGroup | null>(null)
  const remove = useMutation({ mutationFn: (g: DeviceGroup) => api.delete(`/groups/${g.id}`), onSuccess: () => { setDeleting(null); setEditing(null); queryClient.invalidateQueries({ queryKey: ['groups'] }) }, onError: () => setDeleting(null) })
  return (
    <>
      <div className="page-head">
        <div>
          <h1>Device groups</h1>
          <p>Groups limit what a user can reach, and choose devices for maintenance and alert checkers. Pick devices by hand, or by rules that keep the group up to date.</p>
        </div>
        <button type="button" className="btn primary" onClick={() => setEditing('new')}><Plus size={15} aria-hidden="true" /> Add group</button>
      </div>
      {groups.data && (
        <ul className="slist" aria-label="Device groups">
          {groups.data.length === 0 && <li className="slist-empty">No groups. Add one to limit what someone can reach, or to put several devices in maintenance at once.</li>}
          {groups.data.map(g => (
            <li key={g.id} className="slist-row" onClick={() => setEditing(g)}>
              <div><span className="slist-name">{g.name}</span><span className="slist-sub">{g.rules.length ? describeRules(g.rules, g.match_any, fieldNames) : 'Chosen by hand'}</span></div>
              <div className="slist-facts">{count(g.devices.length)} {g.devices.length === 1 ? 'device' : 'devices'}</div>
              <div className="slist-flags">{g.rules.length > 0 && <span className="flag off"><ListFilter size={12} aria-hidden="true" /> By rules</span>}</div>
              <div className="slist-side"><button type="button" className="btn small" onClick={e => { e.stopPropagation(); setEditing(g) }}>Edit</button></div>
            </li>
          ))}
        </ul>
      )}
      {editing && devices.data && <GroupForm key={editing === 'new' ? 'new' : editing.id} start={editing === 'new' ? null : editing} devices={devices.data} onDone={() => setEditing(null)} onDelete={g => setDeleting(g)} />}
      <Confirm open={!!deleting} title={`Delete ${deleting?.name}?`} body="Users limited to this group lose access to its devices." confirm="Delete group" busy={remove.isPending} onConfirm={() => deleting && remove.mutate(deleting)} onCancel={() => setDeleting(null)} />
    </>
  )
}
