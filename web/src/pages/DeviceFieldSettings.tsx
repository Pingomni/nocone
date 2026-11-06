import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { useState, type FormEvent } from 'react'
import { Card, Confirm, usePageTitle } from '../components/ui'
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
  const refresh = () => queryClient.invalidateQueries({ queryKey: ['device-fields'] })
  const save = useMutation({
    mutationFn: (d: Draft) => {
      const body = { name: d.name, kind: d.kind, choices: d.choices.split('\n'), show_in_list: d.show_in_list }
      return d.id ? api.put(`/device-fields/${d.id}`, body) : api.post('/device-fields', body)
    },
    onSuccess: () => { setDraft(EMPTY); refresh() },
  })
  const remove = useMutation({
    mutationFn: (f: DeviceField) => api.delete(`/device-fields/${f.id}`),
    onSuccess: () => { setDeleting(null); refresh(); queryClient.invalidateQueries({ queryKey: ['devices'] }) },
    onError: () => setDeleting(null),
  })
  function submit(event: FormEvent) {
    event.preventDefault()
    save.mutate(draft)
  }
  const set = (change: Partial<Draft>) => { save.reset(); setDraft({ ...draft, ...change }) }

  return (
    <>
      <div className="head"><h1>Device fields<span className="sub">Your own details for each device, such as owner, contract or rack. They show on each device's page, can be columns on the device list, and can pick devices for groups and rules.</span></h1></div>
      <Card title={draft.id ? `Change ${draft.name || 'field'}` : 'New field'}>
        <form className="form" onSubmit={submit}>
          {save.isError && <div className="flash" role="alert">{save.error.message}</div>}
          <div className="row even">
            <label className="field">Name<input className="input" required maxLength={60} value={draft.name} onChange={e => set({ name: e.target.value })} placeholder="Owner" /></label>
            <label className="field">Holds<select className="input" value={draft.kind} onChange={e => set({ kind: e.target.value as DeviceField['kind'] })}>
              {KINDS.map(([k, name, example]) => <option key={k} value={k}>{name}, such as {example.toLowerCase()}</option>)}
            </select></label>
          </div>
          {draft.kind === 'choice' && (
            <label className="field">Choices <span className="hint">One per line.</span><textarea className="input" rows={4} value={draft.choices} onChange={e => set({ choices: e.target.value })} placeholder={'Gold\nSilver\nBronze'} /></label>
          )}
          <label className="check"><input type="checkbox" checked={draft.show_in_list} onChange={e => set({ show_in_list: e.target.checked })} /> Show as a column on the device list</label>
          <div className="form-actions">
            <button className="btn primary" disabled={save.isPending}>{draft.id ? 'Save field' : 'Add field'}</button>
            {draft.id && <button type="button" className="btn" onClick={() => setDraft(EMPTY)}>Cancel</button>}
          </div>
        </form>
      </Card>
      <Card title="Fields">
        {list.isError && <p role="alert">Couldn't load the fields.</p>}
        {list.data?.length === 0 && <p className="dim">No fields yet.</p>}
        {!!list.data?.length && (
          <div className="tbl">
            <table>
              <thead><tr><th>Field</th><th>Holds</th><th>On the list</th><th className="num">Devices filled in</th><th /></tr></thead>
              <tbody>
                {list.data.map(f => (
                  <tr key={f.id}>
                    <td>{f.name}</td>
                    <td>{KIND_NAME[f.kind]}{f.kind === 'choice' && <span className="dim">: {f.choices.join(', ')}</span>}</td>
                    <td>{f.show_in_list ? 'Yes' : <span className="dim">No</span>}</td>
                    <td className="num">{count(f.used)}</td>
                    <td className="nw">
                      <button className="btn" onClick={() => setDraft({ id: f.id, name: f.name, kind: f.kind, choices: f.choices.join('\n'), show_in_list: f.show_in_list })}>Change</button>{' '}
                      <button className="btn" onClick={() => setDeleting(f)}>Delete</button>
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        )}
        {remove.isError && <div className="flash" role="alert">{remove.error.message}</div>}
      </Card>
      <Confirm open={!!deleting} title={`Delete field "${deleting?.name}"?`}
        body={deleting?.used ? `Its values on ${count(deleting.used)} ${deleting.used === 1 ? 'device are' : 'devices are'} deleted too, and groups or rules that look at it stop matching.` : 'No device has a value for it yet.'}
        confirm="Delete field" busy={remove.isPending} onConfirm={() => deleting && remove.mutate(deleting)} onCancel={() => setDeleting(null)} />
    </>
  )
}
