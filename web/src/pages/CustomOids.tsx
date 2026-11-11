import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { FlaskConical, Pencil, Plus, Trash2 } from 'lucide-react'
import { useState } from 'react'
import { Link } from 'react-router-dom'
import { DataTable } from '../components/DataTable'
import { Confirm, usePageTitle } from '../components/ui'
import { api } from '../lib/api'
import { count } from '../lib/format'
import { deviceName, type Device } from '../lib/types'
import { Drawer } from '../components/Drawer'
import { brandName } from '../lib/brand'

export interface CustomOid {
  id: string
  name: string
  oid: string
  counter: boolean
  unit: string
  scale: number
  description: string
  device_ids: string[]
}

interface Reading { text: string; number: number; is_number: boolean; type: string }

const EMPTY: CustomOid = { id: '', name: '', oid: '', counter: false, unit: '', scale: 1, description: '', device_ids: [] }
const KEY = ['custom-oids']

function OidForm({ start, devices, onDone }: { start: CustomOid; devices: Device[]; onDone: () => void }) {
  const queryClient = useQueryClient()
  const [draft, setDraft] = useState(start)
  const [filter, setFilter] = useState('')
  const snmpDevices = devices.filter(d => d.snmp_version !== 'none')
  const [tryOn, setTryOn] = useState(start.device_ids[0] ?? snmpDevices[0]?.id ?? '')
  const set = (patch: Partial<CustomOid>) => setDraft({ ...draft, ...patch })
  const save = useMutation({
    mutationFn: () => (draft.id ? api.put(`/custom-oids/${draft.id}`, draft) : api.post('/custom-oids', draft)),
    onSuccess: () => { queryClient.invalidateQueries({ queryKey: KEY }); onDone() },
  })
  const test = useMutation({ mutationFn: () => api.post<Reading>('/custom-oids/test', { device_id: tryOn, oid: draft.oid }) })
  const chosen = new Set(draft.device_ids)
  const shown = snmpDevices.filter(d => !filter || deviceName(d).toLowerCase().includes(filter.toLowerCase()) || d.host.includes(filter))
  const toggle = (id: string) => set({ device_ids: chosen.has(id) ? draft.device_ids.filter(x => x !== id) : [...draft.device_ids, id] })
  const scaled = test.data?.is_number ? test.data.number * (draft.scale || 1) : null
  return (
    <Drawer wide open onClose={onDone} onSubmit={() => save.mutate()} title={draft.id ? start.name : 'Add a custom OID'}
      sub={`A reading ${brandName()} doesn't collect by itself, graphed on its device's Health tab.`}
      footer={<><button className="btn primary" disabled={save.isPending}>{draft.id ? 'Save changes' : 'Add'}</button><button type="button" className="btn" onClick={onDone}>Cancel</button></>}>
      <div className="oid-grid">
        <label className="field">Name<input className="input" required maxLength={80} value={draft.name} onChange={e => set({ name: e.target.value })} placeholder="DHCP leases" /></label>
        <label className="field">OID<input className="input mono" required value={draft.oid} onChange={e => set({ oid: e.target.value })} placeholder="1.3.6.1.4.1.9.9.150.1.1.1.0" /><small className="dim">Numeric, with its index, such as .0 for a single value.</small></label>
        <label className="field">Kind of value
          <select className="input" value={draft.counter ? 'counter' : 'gauge'} onChange={e => set({ counter: e.target.value === 'counter' })}>
            <option value="gauge">A level, shown as it is (sessions, temperature, free space)</option>
            <option value="counter">A running total, shown per second (packets, bytes, errors)</option>
          </select>
        </label>
        <label className="field">Unit<input className="input" maxLength={16} value={draft.unit} onChange={e => set({ unit: e.target.value })} placeholder={draft.counter ? '/s' : 'leases'} /></label>
        <label className="field">Multiply by<input className="input" type="number" step="any" value={draft.scale} onChange={e => set({ scale: Number(e.target.value) })} /><small className="dim">For example 0.1 when the device reports tenths.</small></label>
        <label className="field">Description<input className="input" maxLength={500} value={draft.description} onChange={e => set({ description: e.target.value })} placeholder="Optional" /></label>
      </div>

      <div className="oid-try">
        <label className="field">Try it on
          <select className="input" value={tryOn} onChange={e => { setTryOn(e.target.value); test.reset() }}>
            {snmpDevices.map(d => <option key={d.id} value={d.id}>{deviceName(d)}</option>)}
          </select>
        </label>
        <button type="button" className="btn" disabled={!tryOn || !draft.oid || test.isPending} onClick={() => test.mutate()}><FlaskConical size={15} aria-hidden="true" /> {test.isPending ? 'Reading…' : 'Read it now'}</button>
        <span role="status" className="oid-result">
          {test.isError && <span className="text-critical">{test.error.message}</span>}
          {test.data && (test.data.is_number
            ? <>The device answered <strong>{test.data.text}</strong> ({test.data.type}){draft.scale !== 1 && scaled != null && <>, shown as <strong>{scaled.toLocaleString('en-US', { maximumFractionDigits: 3 })} {draft.unit}</strong></>}{draft.counter && ', and its change per second is what will be graphed'}.</>
            : <span className="text-warning">The device answered “{test.data.text}” ({test.data.type}), which isn't a number, so it can't be graphed.</span>)}
        </span>
      </div>

      <fieldset className="oid-devices">
        <legend>Read it from <small className="dim">{count(draft.device_ids.length)} of {count(snmpDevices.length)} devices</small></legend>
        <div className="oid-devices-tools">
          <input className="input compact" type="search" placeholder="Find a device" aria-label="Find a device" value={filter} onChange={e => setFilter(e.target.value)} />
          <button type="button" className="btn small" onClick={() => set({ device_ids: [...new Set([...draft.device_ids, ...shown.map(d => d.id)])] })}>Choose {filter ? 'these' : 'all'}</button>
          <button type="button" className="btn small" onClick={() => set({ device_ids: draft.device_ids.filter(id => !shown.some(d => d.id === id)) })}>Clear {filter ? 'these' : 'all'}</button>
        </div>
        <div className="oid-device-list">
          {shown.map(d => (
            <label key={d.id} className="check"><input type="checkbox" checked={chosen.has(d.id)} onChange={() => toggle(d.id)} /> {deviceName(d)} <small className="dim">{d.host}</small></label>
          ))}
          {shown.length === 0 && <p className="dim">No device matches.</p>}
        </div>
      </fieldset>

      {save.isError && <div className="notice" role="alert">{save.error.message}</div>}
    </Drawer>
  )
}

export function CustomOids({ canWrite }: { canWrite: boolean }) {
  usePageTitle('Custom OIDs')
  const queryClient = useQueryClient()
  const list = useQuery({ queryKey: KEY, queryFn: () => api.get<CustomOid[]>('/custom-oids') })
  const devices = useQuery({ queryKey: ['devices'], queryFn: () => api.get<Device[]>('/devices') })
  const [editing, setEditing] = useState<CustomOid | null>(null)
  const [deleting, setDeleting] = useState<CustomOid | null>(null)
  const remove = useMutation({
    mutationFn: (c: CustomOid) => api.delete(`/custom-oids/${c.id}`),
    onSuccess: () => { queryClient.invalidateQueries({ queryKey: KEY }); setDeleting(null) },
    onError: () => setDeleting(null),
  })
  const names = new Map((devices.data ?? []).map(d => [d.id, deviceName(d)]))
  return (
    <>
      <div className="head">
        <h1>Custom OIDs<span className="sub">Any SNMP value you want graphed, read on every poll from the devices you choose</span></h1>
        {canWrite && !editing && <button type="button" className="btn primary" onClick={() => setEditing(EMPTY)}><Plus size={15} aria-hidden="true" /> Add custom OID</button>}
      </div>
      {editing && devices.data && <OidForm key={editing.id || 'new'} start={editing} devices={devices.data} onDone={() => setEditing(null)} />}
      {(list.isError || remove.isError) && <div className="notice" role="alert">{(list.error ?? remove.error)?.message}</div>}
      {list.isPending && <p role="status" className="loading">Loading…</p>}
      {list.data?.length === 0 && !editing && (
        <div className="card empty">
          <h2>No custom OIDs yet</h2>
          <p>Graph something {brandName()} doesn't collect by itself, such as DHCP leases, a queue length or a UPS's runtime. Each reading gets graphs, history and limits on its device's Health tab.</p>
          {canWrite && <button type="button" className="btn primary" onClick={() => setEditing(EMPTY)}>Add your first</button>}
        </div>
      )}
      {!!list.data?.length && (
        <section className="card">
          <DataTable id="custom-oids" exportName="custom-oids" rows={list.data} rowKey={c => c.id} defaultSort="name" columns={[
            { key: 'name', label: 'Name', fixed: true, value: c => c.name, render: c => <><strong>{c.name}</strong>{c.description && <div className="dim">{c.description}</div>}</> },
            { key: 'oid', label: 'OID', value: c => c.oid, render: c => <code className="mono">{c.oid}</code> },
            { key: 'kind', label: 'Kind', value: c => (c.counter ? 'Per second' : 'Level') },
            { key: 'unit', label: 'Unit', value: c => c.unit },
            { key: 'scale', label: 'Multiply by', num: true, value: c => c.scale },
            { key: 'devices', label: 'Devices', num: true, value: c => c.device_ids.length, render: c => (
              <span title={c.device_ids.map(id => names.get(id) ?? id).join(', ')}>
                {c.device_ids.length === 1 ? <Link to={`/devices/${c.device_ids[0]}?tab=health`}>{names.get(c.device_ids[0]) ?? '1'}</Link> : count(c.device_ids.length)}
              </span>
            ) },
            ...(canWrite ? [{ key: 'actions', label: '', value: () => '', render: (c: CustomOid) => (
              <span className="row-actions">
                <button type="button" className="btn small" aria-label={`Change ${c.name}`} onClick={() => setEditing(c)}><Pencil size={14} aria-hidden="true" /></button>
                <button type="button" className="btn small danger" aria-label={`Remove ${c.name}`} onClick={() => setDeleting(c)}><Trash2 size={14} aria-hidden="true" /></button>
              </span>
            ) }] : []),
          ]} />
        </section>
      )}
      <p className="dim">Readings appear on each device's Health tab, under Custom OIDs, after its next poll. From there each has its graph history and limits, and alert checkers can use them.</p>
      <Confirm open={!!deleting} title={`Remove ${deleting?.name ?? ''}?`} body="It stops being read, and its current readings are removed from every device. Graph history already recorded stays in the metric store." confirm="Remove" busy={remove.isPending} onConfirm={() => deleting && remove.mutate(deleting)} onCancel={() => setDeleting(null)} />
    </>
  )
}
