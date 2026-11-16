import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Plus, Trash2 } from 'lucide-react'
import { useState, type FormEvent } from 'react'
import { Link } from 'react-router-dom'
import { Drawer } from '../components/Drawer'
import { Confirm, Status, usePageTitle } from '../components/ui'
import { api } from '../lib/api'
import { ago, count } from '../lib/format'
import { deviceName, type Device } from '../lib/types'

export interface Item { name: string; path: string; unit?: string; scale?: number }
interface Prom { metrics: string[]; labels?: string[] }
interface Source {
  id: string; template?: string; device_id: string; device_name: string; name: string; kind: 'json' | 'prometheus'; url: string; has_headers: boolean
  interval_s: number; items: Item[]; prom: Prom; enabled: boolean; last_run_at: string | null; last_error: string; last_count: number
}
interface Reading { key: string; name: string; value: number | null; text?: string; unit?: string }

interface Form {
  device_id: string; name: string; kind: 'json' | 'prometheus'; url: string; headers: string; keep_headers: boolean; interval_s: number
  items: Item[]; metrics: string; labels: string; enabled: boolean
}

const blank = (): Form => ({ device_id: '', name: '', kind: 'json', url: '', headers: '', keep_headers: false, interval_s: 60, items: [{ name: '', path: '', unit: '' }], metrics: '', labels: '', enabled: true })

const every = (s: number) => (s % 3600 === 0 ? `every ${s / 3600} h` : s % 60 === 0 ? `every ${s / 60} min` : `every ${s} s`)

function body(f: Form) {
  return {
    device_id: f.device_id, name: f.name, kind: f.kind, url: f.url, headers: f.headers, keep_headers: f.keep_headers, interval_s: Number(f.interval_s), enabled: f.enabled,
    items: f.kind === 'json' ? f.items.filter(i => i.name.trim() || i.path.trim()).map(i => ({ ...i, scale: i.scale ? Number(i.scale) : undefined })) : [],
    prom: { metrics: f.metrics.split(/[\s,]+/).filter(Boolean), labels: f.labels.split(/[\n,]+/).map(l => l.trim()).filter(Boolean) },
  }
}

// Measures read from web APIs and Prometheus endpoints, kept on a device like any other.
export function CustomMetrics({ canWrite }: { canWrite: boolean }) {
  usePageTitle('Custom metrics')
  const queryClient = useQueryClient()
  const sources = useQuery({ queryKey: ['metric-sources'], queryFn: () => api.get<Source[]>('/metric-sources'), refetchInterval: 30_000 })
  const devices = useQuery({ queryKey: ['devices'], queryFn: () => api.get<Device[]>('/devices'), enabled: canWrite })
  const [editing, setEditing] = useState<Source | 'new' | null>(null)
  const [deleting, setDeleting] = useState<Source | null>(null)
  const [form, setForm] = useState<Form>(blank)
  const refresh = () => queryClient.invalidateQueries({ queryKey: ['metric-sources'] })
  const open = (s: Source | 'new') => {
    setEditing(s)
    save.reset()
    tryIt.reset()
    setForm(s === 'new' ? blank() : {
      device_id: s.device_id, name: s.name, kind: s.kind, url: s.url, headers: '', keep_headers: s.has_headers, interval_s: s.interval_s,
      items: s.items.length ? s.items : [{ name: '', path: '' }], metrics: (s.prom.metrics ?? []).join(', '), labels: (s.prom.labels ?? []).join('\n'), enabled: s.enabled,
    })
  }
  const id = editing && editing !== 'new' ? editing.id : ''
  const save = useMutation({
    mutationFn: () => (id ? api.put(`/metric-sources/${id}`, body(form)) : api.post('/metric-sources', body(form))),
    onSuccess: () => { setEditing(null); refresh() },
  })
  const tryIt = useMutation({ mutationFn: () => api.post<{ readings: Reading[]; problems: string[] }>('/metric-sources/try', { ...body(form), id }) })
  const remove = useMutation({ mutationFn: (s: Source) => api.delete(`/metric-sources/${s.id}`), onSuccess: () => { setDeleting(null); refresh() } })
  const set = (change: Partial<Form>) => setForm(f => ({ ...f, ...change }))
  const submit = (e?: FormEvent) => { e?.preventDefault(); save.mutate() }
  const list = sources.data ?? []
  return (
    <>
      <div className="head">
        <h1>Custom metrics<span className="sub">Measures read from a web API's JSON or a Prometheus endpoint, kept on a device with graphs and history, and usable in alert rules. For SNMP values, use <Link to="/devices/custom-oids">Custom OIDs</Link>.</span></h1>
        {canWrite && <button type="button" className="btn primary" onClick={() => open('new')}><Plus size={15} aria-hidden="true" /> Add a source</button>}
      </div>
      {sources.isError && <div className="notice" role="alert">{sources.error.message}</div>}
      {sources.data && (
        <ul className="slist" aria-label="Sources">
          {list.length === 0 && <li className="slist-empty">No sources yet. Add one to read, say, a UPS's battery from its web API, or a server's load from its Prometheus exporter.</li>}
          {list.map(s => (
            <li key={s.id} className={s.enabled ? 'slist-row' : 'slist-row off'} onClick={() => canWrite && !s.template && open(s)}>
              <div><span className="slist-name">{s.name}</span><span className="slist-sub">{s.kind === 'json' ? 'JSON' : 'Prometheus'} from {(() => { try { return new URL(s.url).host } catch { return s.url } })()}, on <Link to={`/devices/${s.device_id}?tab=health`} onClick={e => e.stopPropagation()}>{s.device_name}</Link></span></div>
              <div className="slist-facts">{s.last_run_at ? `${count(s.last_count)} ${s.last_count === 1 ? 'value' : 'values'}, ${every(s.interval_s)}` : `Not read yet, ${every(s.interval_s)}`}</div>
              <div className="slist-flags">
                {s.template && <Link className="flag" to="/devices/templates" onClick={e => e.stopPropagation()} title="Made by a template, and changed there">{s.template}</Link>}
                {!s.enabled && <span className="flag off">Off</span>}
                {s.enabled && s.last_error && <span className="flag warn" title={s.last_error}>Problem</span>}
              </div>
              <div className="slist-side"><span className="slist-when">{s.last_run_at ? ago(s.last_run_at) : ''}</span>{canWrite && !s.template && <button type="button" className="btn small" onClick={e => { e.stopPropagation(); open(s) }}>Edit</button>}</div>
            </li>
          ))}
        </ul>
      )}
      <Drawer wide open={!!editing} onClose={() => setEditing(null)} onSubmit={submit} title={editing === 'new' ? 'Add a source' : form.name || 'Source'}
        sub="Read measures from a web address on a schedule. They appear on the device under Health, Custom metrics."
        footer={<>
          <button className="btn primary" disabled={save.isPending}>{editing === 'new' ? 'Add source' : 'Save changes'}</button>
          <button type="button" className="btn" disabled={tryIt.isPending} onClick={() => tryIt.mutate()}>{tryIt.isPending ? 'Reading…' : 'Try it'}</button>
          <button type="button" className="btn" onClick={() => setEditing(null)}>Cancel</button>
          {editing && editing !== 'new' && <button type="button" className="btn danger" style={{ marginLeft: 'auto' }} onClick={() => { setDeleting(editing); setEditing(null) }}>Delete</button>}
        </>}>
        {save.isError && <div className="flash" role="alert">{save.error.message}</div>}
        {editing && editing !== 'new' && editing.last_error && <div className="notice" role="status">Last time: {editing.last_error}</div>}
        <div className="row even">
          <label className="field">Name<input className="input" required maxLength={80} placeholder="UPS battery" value={form.name} onChange={e => set({ name: e.target.value })} /></label>
          <label className="field">On device <span className="hint">The measures belong to it.</span>
            <select className="input" required value={form.device_id} onChange={e => set({ device_id: e.target.value })}>
              <option value="">Choose…</option>
              {(devices.data ?? []).map(d => <option key={d.id} value={d.id}>{deviceName(d)}</option>)}
            </select></label>
        </div>
        <SourceFields form={form} set={set} />
        <label className="check"><input type="checkbox" checked={form.enabled} onChange={e => set({ enabled: e.target.checked })} /> Read it on schedule</label>
        {tryIt.isError && <div className="flash" role="alert">{tryIt.error.message}</div>}
        {tryIt.data && (
          <section className="source-try" role="status">
            <h3>Read just now: {tryIt.data.readings.length === 1 ? '1 value' : `${count(tryIt.data.readings.length)} values`}. Nothing was saved.</h3>
            {tryIt.data.problems.map(p => <p key={p} className="flash">{p}</p>)}
            {tryIt.data.readings.length > 0 && (
              <div className="tbl"><table>
                <thead><tr><th>Name</th><th className="num">Value</th></tr></thead>
                <tbody>{tryIt.data.readings.slice(0, 50).map(r => <tr key={r.key}><td className="mono">{r.name}</td><td className="num">{r.value == null ? <Status kind="off">{r.text || 'empty'}</Status> : `${r.value}${r.unit ? ` ${r.unit}` : ''}`}</td></tr>)}</tbody>
              </table></div>
            )}
          </section>
        )}
      </Drawer>
      <Confirm open={!!deleting} title={`Delete ${deleting?.name}?`} body="Its measures are removed from the device, with their alert state. Graph history already kept stays until it ages out." confirm="Delete source" busy={remove.isPending} onConfirm={() => deleting && remove.mutate(deleting)} onCancel={() => setDeleting(null)} />
    </>
  )
}

export interface SourceForm { kind: 'json' | 'prometheus'; url: string; headers: string; keep_headers: boolean; interval_s: number; items: Item[]; metrics: string; labels: string }

// What to read and from where: shared by a device's own sources and a template's.
export function SourceFields<F extends SourceForm>({ form, set, template }: { form: F; set: (change: Partial<F>) => void; template?: boolean }) {
  const setItem = (i: number, change: Partial<Item>) => set({ items: form.items.map((it, k) => (k === i ? { ...it, ...change } : it)) } as Partial<F>)
  return (
    <>
        <div className="segmented source-kind" role="group" aria-label="What the address answers with">
          <button type="button" aria-pressed={form.kind === 'json'} onClick={() => set({ kind: 'json' } as Partial<F>)}>JSON from a web API</button>
          <button type="button" aria-pressed={form.kind === 'prometheus'} onClick={() => set({ kind: 'prometheus' } as Partial<F>)}>Prometheus endpoint</button>
        </div>
        <div className="row">
          <label className="field" style={{ flex: 3 }}>Address<input className="input" required type="url" spellCheck={false} placeholder={template ? (form.kind === 'json' ? 'https://{host}/api/status' : 'http://{host}:9100/metrics') : form.kind === 'json' ? 'https://ups-1.example.net/api/status' : 'http://10.0.0.5:9100/metrics'} value={form.url} onChange={e => set({ url: e.target.value } as Partial<F>)} /></label>
          <label className="field" style={{ flex: 1 }}>Read every<select className="input" value={form.interval_s} onChange={e => set({ interval_s: Number(e.target.value) } as Partial<F>)}>
            {[30, 60, 120, 300, 600, 1800, 3600].map(s => <option key={s} value={s}>{s < 60 ? `${s} seconds` : s === 60 ? '1 minute' : s < 3600 ? `${s / 60} minutes` : '1 hour'}</option>)}
          </select></label>
        </div>
        <label className="field">Headers <span className="hint">Optional. One a line, such as Authorization: Bearer abc. Kept sealed and never shown again.{form.keep_headers && ' The saved ones are kept unless you type new ones.'}</span>
          <textarea className="input mono" rows={2} spellCheck={false} autoComplete="off" placeholder={form.keep_headers ? 'Saved headers are kept' : 'X-Api-Key: …'} value={form.headers} onChange={e => set({ headers: e.target.value } as Partial<F>)} /></label>
        {form.kind === 'json' ? (
          <fieldset className="source-items">
            <legend>Values to read</legend>
            <p className="hint">Where each is in the answer, with dots and brackets: <code>battery.charge</code>, <code>data.fans[0].rpm</code>. Numbers, numbers in quotes and true or false are kept as numbers; anything else as text.</p>
            {form.items.map((it, i) => (
              <div className="source-item" key={i}>
                <input className="input" aria-label={`Value ${i + 1}: name`} placeholder="Name" value={it.name} onChange={e => setItem(i, { name: e.target.value })} />
                <input className="input mono" aria-label={`Value ${i + 1}: where in the answer`} spellCheck={false} placeholder="battery.charge" value={it.path} onChange={e => setItem(i, { path: e.target.value })} />
                <input className="input" aria-label={`Value ${i + 1}: unit`} placeholder="Unit" value={it.unit ?? ''} onChange={e => setItem(i, { unit: e.target.value })} />
                <input className="input" aria-label={`Value ${i + 1}: multiply by`} type="number" step="any" placeholder="× 1" value={it.scale ?? ''} onChange={e => setItem(i, { scale: e.target.value === '' ? undefined : Number(e.target.value) })} />
                <button type="button" className="btn small danger" aria-label={`Remove value ${i + 1}`} disabled={form.items.length === 1} onClick={() => set({ items: form.items.filter((_, k) => k !== i) } as Partial<F>)}><Trash2 size={14} aria-hidden="true" /></button>
              </div>
            ))}
            <button type="button" className="btn small" disabled={form.items.length >= 50} onClick={() => set({ items: [...form.items, { name: '', path: '' }] } as Partial<F>)}><Plus size={14} aria-hidden="true" /> Add a value</button>
          </fieldset>
        ) : (
          <div className="row even">
            <label className="field">Metrics to keep <span className="hint">Names, separated by commas. * stands for anything: node_load*, node_filesystem_avail_bytes.</span>
              <input className="input mono" required spellCheck={false} placeholder="node_load1, node_filesystem_avail_bytes" value={form.metrics} onChange={e => set({ metrics: e.target.value } as Partial<F>)} /></label>
            <label className="field">Only with labels <span className="hint">Optional, one a line: fstype!=tmpfs, job=node. At most 200 series are kept.</span>
              <textarea className="input mono" rows={2} spellCheck={false} value={form.labels} onChange={e => set({ labels: e.target.value } as Partial<F>)} /></label>
          </div>
        )}
    </>
  )
}
