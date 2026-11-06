import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Plus } from 'lucide-react'
import { useState } from 'react'
import { Drawer, DrawerDanger } from '../components/Drawer'
import { Confirm, usePageTitle } from '../components/ui'
import { api } from '../lib/api'
import { count } from '../lib/format'
import type { DeviceField } from '../lib/types'

const KINDS: [DeviceField['kind'], string, string][] = [
  ['text', 'Text', 'Owner, rack, serial number'],
  ['number', 'Number', 'Rack unit, monthly cost'],
  ['date', 'Date', 'Warranty or contract end'],
  ['choice', 'Choice', 'Tier: Gold, Silver, Bronze'],
  ['link', 'Link', 'Ticket, circuit or supplier page'],
]
const KIND_NAME = Object.fromEntries(KINDS.map(([k, n]) => [k, n]))

interface Draft { id: string; name: string; kind: DeviceField['kind']; choices: string; show_in_list: boolean }
const EMPTY: Draft = { id: '', name: '', kind: 'text', choices: '', show_in_list: false }

export function DeviceFieldSettings() {
  usePageTitle('Device fields')
  const queryClient = useQueryClient()
  const list = useQuery({ queryKey: ['device-fields'], queryFn: () => api.get<DeviceField[]>('/device-fields') })
  const [draft, setDraft] = useState<Draft>(EMPTY)
  const [deleting, setDeleting] = useState<DeviceField | null>(null)
  const [open, setOpen] = useState(false)
  const edit = (f: DeviceField) => { save.reset(); setDraft({ id: f.id, name: f.name, kind: f.kind, choices: f.choices.join('\n'), show_in_list: f.show_in_list }); setOpen(true) }
  const refresh = () => queryClient.invalidateQueries({ queryKey: ['device-fields'] })
  const save = useMutation({
    mutationFn: (d: Draft) => {
      const body = { name: d.name, kind: d.kind, choices: d.choices.split('\n'), show_in_list: d.show_in_list }
      return d.id ? api.put(`/device-fields/${d.id}`, body) : api.post('/device-fields', body)
    },
    onSuccess: () => { setDraft(EMPTY); setOpen(false); refresh() },
  })
  const remove = useMutation({
    mutationFn: (f: DeviceField) => api.delete(`/device-fields/${f.id}`),
    onSuccess: () => { setDeleting(null); setOpen(false); setDraft(EMPTY); refresh(); queryClient.invalidateQueries({ queryKey: ['devices'] }) },
    onError: () => setDeleting(null),
  })
  const set = (change: Partial<Draft>) => { save.reset(); setDraft({ ...draft, ...change }) }

  const close = () => { setDraft(EMPTY); setOpen(false); save.reset() }
  return (
    <>
      <div className="page-head">
        <div>
          <h1>Device fields</h1>
          <p>Your own details for each device, such as owner, contract or rack. They show on each device's page, can be columns on the device list, and can pick devices for groups and rules.</p>
        </div>
        <button type="button" className="btn primary" onClick={() => { setDraft(EMPTY); setOpen(true) }}><Plus size={15} aria-hidden="true" /> Add field</button>
      </div>
      {list.isError && <div className="notice" role="alert">Couldn't load the fields.</div>}
      {list.data && (
        <ul className="slist" aria-label="Device fields">
          {list.data.length === 0 && <li className="slist-empty">No fields yet. Add one for something you track about each device, such as who owns it.</li>}
          {list.data.map(f => (
            <li key={f.id} className="slist-row" onClick={() => edit(f)}>
              <div><span className="slist-name">{f.name}</span><span className="slist-sub">{KIND_NAME[f.kind]}{f.kind === 'choice' && `: ${f.choices.join(', ')}`}</span></div>
              <div className="slist-facts">{f.used === 0 ? 'Not filled in yet' : `Filled in on ${count(f.used)} ${f.used === 1 ? 'device' : 'devices'}`}</div>
              <div className="slist-flags">{f.show_in_list && <span className="flag off">Column on the device list</span>}</div>
              <div className="slist-side"><button type="button" className="btn small" onClick={e => { e.stopPropagation(); edit(f) }}>Edit</button></div>
            </li>
          ))}
        </ul>
      )}
      <Drawer open={open} onClose={close} onSubmit={() => save.mutate(draft)} title={draft.id ? draft.name || 'Field' : 'Add field'}
        footer={<><button className="btn primary" disabled={save.isPending}>{draft.id ? 'Save changes' : 'Add field'}</button><button type="button" className="btn" onClick={close}>Cancel</button></>}>
        {save.isError && <div className="flash" role="alert">{save.error.message}</div>}
        <label className="field">Name<input className="input" required autoFocus maxLength={60} value={draft.name} onChange={e => set({ name: e.target.value })} placeholder="Owner" /></label>
        <label className="field">Holds<select className="input" value={draft.kind} onChange={e => set({ kind: e.target.value as DeviceField['kind'] })}>
          {KINDS.map(([k, name, example]) => <option key={k} value={k}>{name}, such as {example.toLowerCase()}</option>)}
        </select></label>
        {draft.kind === 'choice' && <label className="field">Choices<textarea className="input" rows={5} value={draft.choices} onChange={e => set({ choices: e.target.value })} placeholder={'Gold\nSilver\nBronze'} /><span className="hint">One per line.</span></label>}
        <label className="check"><input type="checkbox" checked={draft.show_in_list} onChange={e => set({ show_in_list: e.target.checked })} /> Show as a column on the device list</label>
        {draft.id && (
          <DrawerDanger><button type="button" className="btn danger" onClick={() => { const f = list.data?.find(x => x.id === draft.id); if (f) setDeleting(f) }}>Delete field</button></DrawerDanger>
        )}
      </Drawer>
      <Confirm open={!!deleting} title={`Delete field "${deleting?.name}"?`}
        body={deleting?.used ? `Its values on ${count(deleting.used)} ${deleting.used === 1 ? 'device are' : 'devices are'} deleted too, and groups or rules that look at it stop matching.` : 'No device has a value for it yet.'}
        confirm="Delete field" busy={remove.isPending} onConfirm={() => deleting && remove.mutate(deleting)} onCancel={() => setDeleting(null)} />
    </>
  )
}
