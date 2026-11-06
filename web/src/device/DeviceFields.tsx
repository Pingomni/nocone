import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { useState } from 'react'
import { Link } from 'react-router-dom'
import { api } from '../lib/api'
import type { DeviceField } from '../lib/types'

/** A field's value as text, or a link that opens in a new tab. */
export function FieldValue({ field, value }: { field: DeviceField; value?: string }) {
  if (!value) return <span className="dim">–</span>
  if (field.kind === 'link') return <a href={value} target="_blank" rel="noopener noreferrer">{value.replace(/^https?:\/\//, '')}</a>
  if (field.kind === 'date') return <span>{new Date(value + 'T00:00:00').toLocaleDateString(undefined, { year: 'numeric', month: 'short', day: 'numeric' })}</span>
  return <span>{value}</span>
}

function FieldInput({ field, value, onChange }: { field: DeviceField; value: string; onChange: (v: string) => void }) {
  const label = field.name
  switch (field.kind) {
    case 'choice':
      return <select className="input" aria-label={label} value={value} onChange={e => onChange(e.target.value)}><option value="">None</option>{field.choices.map(c => <option key={c}>{c}</option>)}</select>
    case 'date':
      return <input className="input" aria-label={label} type="date" value={value} onChange={e => onChange(e.target.value)} />
    case 'number':
      return <input className="input" aria-label={label} inputMode="decimal" value={value} onChange={e => onChange(e.target.value)} />
    case 'link':
      return <input className="input" aria-label={label} type="url" placeholder="https://" value={value} onChange={e => onChange(e.target.value)} />
    default:
      return <input className="input" aria-label={label} maxLength={500} value={value} onChange={e => onChange(e.target.value)} />
  }
}

// The tenant's own fields for one device, such as owner, contract or rack.
export function DeviceFields({ deviceId, values, canWrite, isAdmin }: { deviceId: string; values: Record<string, string>; canWrite: boolean; isAdmin: boolean }) {
  const queryClient = useQueryClient()
  const fields = useQuery({ queryKey: ['device-fields'], queryFn: () => api.get<DeviceField[]>('/device-fields') })
  const [draft, setDraft] = useState<Record<string, string> | null>(null)
  const save = useMutation({
    mutationFn: (d: Record<string, string>) => api.put(`/devices/${deviceId}/fields`, d),
    onSuccess: () => { setDraft(null); queryClient.invalidateQueries({ queryKey: ['device', deviceId] }); queryClient.invalidateQueries({ queryKey: ['devices'] }); queryClient.invalidateQueries({ queryKey: ['device-fields'] }) },
  })
  const list = fields.data ?? []
  if (list.length === 0) {
    return isAdmin ? <section className="panel"><h2 className="panel-title">Details</h2><p className="dim">Add fields such as owner, contract or rack in <Link to="/settings/device-fields">Settings</Link>, and fill them in here.</p></section> : null
  }
  const filled = list.filter(f => values[f.id])
  if (!canWrite && filled.length === 0) return null
  return (
    <section className="panel">
      <h2 className="panel-title">Details{canWrite && draft === null && <button type="button" className="btn small" onClick={() => { save.reset(); setDraft({ ...values }) }}>Edit</button>}</h2>
      {save.isError && <div className="notice" role="alert">{save.error.message}</div>}
      {draft !== null ? (
        <form className="field-form" onSubmit={e => { e.preventDefault(); save.mutate(Object.fromEntries(list.map(f => [f.id, draft[f.id] ?? '']))) }}>
          {list.map(f => (
            <label key={f.id} className="field">{f.name}<FieldInput field={f} value={draft[f.id] ?? ''} onChange={v => setDraft({ ...draft, [f.id]: v })} /></label>
          ))}
          <div className="form-actions">
            <button className="btn primary" disabled={save.isPending}>{save.isPending ? 'Saving…' : 'Save'}</button>
            <button className="btn" type="button" onClick={() => setDraft(null)}>Cancel</button>
          </div>
        </form>
      ) : filled.length === 0 ? <p className="dim">Nothing filled in yet.</p> : (
        <dl className="field-list">
          {list.map(f => <div key={f.id}><dt>{f.name}</dt><dd><FieldValue field={f} value={values[f.id]} /></dd></div>)}
        </dl>
      )}
    </section>
  )
}
