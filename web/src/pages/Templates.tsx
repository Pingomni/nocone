import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Download, Plus, Trash2, Upload } from 'lucide-react'
import { useEffect, useMemo, useRef, useState, type FormEvent } from 'react'
import { Link, useNavigate, useParams } from 'react-router-dom'
import { Drawer } from '../components/Drawer'
import { Confirm, Status, usePageTitle } from '../components/ui'
import { api } from '../lib/api'
import { count } from '../lib/format'
import { deviceName, type AlertRule, type Device, type DeviceGroup } from '../lib/types'
import { SourceFields, type Item, type SourceForm } from './CustomMetrics'

interface TemplateSource { id: string; name: string; kind: 'json' | 'prometheus'; url: string; has_headers: boolean; interval_s: number; items: Item[]; prom: { metrics: string[]; labels?: string[] } }
interface Variable { name: string; value: string }
interface Template {
  id: string; name: string; description: string; custom_oid_ids: string[]; sources: TemplateSource[]; variables: Variable[]
  device_ids: string[]; group_ids: string[]; devices: number; rules: number; updated_at: string
}
interface Example { id: string; name: string; description: string; custom_oids: number; sources: number; rules: number; variables: number }
interface CustomOid { id: string; name: string; oid: string; unit: string }
interface Reading { key: string; name: string; value: number | null; text?: string; unit?: string }

const plural = (n: number, one: string, many: string) => `${count(n)} ${n === 1 ? one : many}`

function contents(t: { custom_oids?: number; sources: number; rules: number; variables: number }, oids: number) {
  const parts = [oids && plural(oids, 'custom OID', 'custom OIDs'), t.sources && plural(t.sources, 'source', 'sources'), t.rules && plural(t.rules, 'alert rule', 'alert rules'), t.variables && plural(t.variables, 'variable', 'variables')].filter(Boolean)
  return parts.length ? parts.join(', ') : 'Empty so far'
}

async function download(id: string) {
  const res = await fetch(`/api/v1/templates/${id}/export`, { credentials: 'same-origin' })
  if (!res.ok) throw new Error('The template could not be exported.')
  const name = /filename="([^"]+)"/.exec(res.headers.get('Content-Disposition') ?? '')?.[1] ?? 'template.json'
  const url = URL.createObjectURL(await res.blob())
  const a = document.createElement('a')
  a.href = url
  a.download = name
  a.click()
  URL.revokeObjectURL(url)
}

// Templates say what to watch on a kind of device. Linking one to devices, or to a group, gives
// them its custom OIDs, sources, alert rules and variable values together.
export function Templates({ canWrite }: { canWrite: boolean }) {
  usePageTitle('Templates')
  const navigate = useNavigate()
  const queryClient = useQueryClient()
  const list = useQuery({ queryKey: ['templates'], queryFn: () => api.get<Template[]>('/templates') })
  const examples = useQuery({ queryKey: ['template-examples'], queryFn: () => api.get<Example[]>('/templates/examples'), staleTime: Infinity })
  const fileInput = useRef<HTMLInputElement>(null)
  const [notice, setNotice] = useState('')
  const importIt = useMutation({
    mutationFn: (body: object) => api.post<{ id: string }>('/templates/import', body),
    onSuccess: r => { queryClient.invalidateQueries({ queryKey: ['templates'] }); queryClient.invalidateQueries({ queryKey: ['alert-rules'] }); navigate(`/devices/templates/${r.id}`) },
  })
  const readFile = async (file: File) => {
    setNotice('')
    try {
      importIt.mutate({ file: JSON.parse(await file.text()) })
    } catch {
      setNotice(`${file.name} isn't a template file.`)
    }
  }
  const have = new Set((list.data ?? []).map(t => t.name.toLowerCase()))
  const offered = (examples.data ?? []).filter(e => !have.has(e.name.toLowerCase()))
  return (
    <>
      <div className="head">
        <h1>Templates<span className="sub">What to watch on a kind of device: custom OIDs, custom metric sources, alert rules and their limits. Link a template to devices or a group, and they all get it.</span></h1>
        {canWrite && (
          <div className="head-actions">
            <button type="button" className="btn" disabled={importIt.isPending} onClick={() => fileInput.current?.click()}><Upload size={15} aria-hidden="true" /> Import a file</button>
            <button type="button" className="btn primary" onClick={() => navigate('/devices/templates/new')}><Plus size={15} aria-hidden="true" /> Add template</button>
            <input ref={fileInput} type="file" accept=".json,application/json" hidden onChange={e => { const f = e.target.files?.[0]; e.target.value = ''; if (f) void readFile(f) }} />
          </div>
        )}
      </div>
      {(notice || importIt.isError) && <div className="flash" role="alert">{notice || importIt.error?.message}</div>}
      {list.isError && <div className="notice" role="alert">{list.error.message}</div>}
      {list.data && (
        <ul className="slist" aria-label="Templates">
          {list.data.length === 0 && <li className="slist-empty">No templates yet. Start from a ready-made one below, or add your own.</li>}
          {list.data.map(t => (
            <li key={t.id} className="slist-row" onClick={() => navigate(`/devices/templates/${t.id}`)}>
              <div><span className="slist-name">{t.name}</span><span className="slist-sub">{t.description || contents({ sources: t.sources.length, rules: t.rules, variables: t.variables.length }, t.custom_oid_ids.length)}</span></div>
              <div className="slist-facts">{t.devices ? plural(t.devices, 'device', 'devices') : 'No devices yet'}</div>
              <div className="slist-flags" />
              <div className="slist-side"><Link className="btn small" to={`/devices/templates/${t.id}`} onClick={e => e.stopPropagation()}>Open</Link></div>
            </li>
          ))}
        </ul>
      )}
      {canWrite && offered.length > 0 && (
        <section className="template-examples" aria-labelledby="ready-made">
          <h2 id="ready-made">Ready-made templates</h2>
          <ul>
            {offered.map(e => (
              <li key={e.id}>
                <div>
                  <strong>{e.name}</strong>
                  <p>{e.description}</p>
                  <small className="dim">{contents(e, e.custom_oids)}</small>
                </div>
                <button type="button" className="btn" disabled={importIt.isPending} onClick={() => importIt.mutate({ example: e.id })}>Add to my templates</button>
              </li>
            ))}
          </ul>
        </section>
      )}
    </>
  )
}

interface SourceDraft extends SourceForm { id: string; name: string }
const blankSource = (): SourceDraft => ({ id: '', name: '', kind: 'prometheus', url: 'http://{host}:9100/metrics', headers: '', keep_headers: false, interval_s: 60, items: [{ name: '', path: '' }], metrics: '', labels: '' })
const draftOf = (s: TemplateSource): SourceDraft => ({ id: s.id, name: s.name, kind: s.kind, url: s.url, headers: '', keep_headers: s.has_headers, interval_s: s.interval_s, items: s.items.length ? s.items : [{ name: '', path: '' }], metrics: (s.prom.metrics ?? []).join(', '), labels: (s.prom.labels ?? []).join('\n') })
function sourceBody(f: SourceDraft) {
  return {
    id: f.id, name: f.name, kind: f.kind, url: f.url, headers: f.headers, keep_headers: f.keep_headers, interval_s: Number(f.interval_s),
    items: f.kind === 'json' ? f.items.filter(i => i.name.trim() || i.path.trim()) : [],
    prom: { metrics: f.metrics.split(/[\s,]+/).filter(Boolean), labels: f.labels.split(/[\n,]+/).map(l => l.trim()).filter(Boolean) },
  }
}
const hostOf = (d?: Device) => (d ? (d.host.includes(':') && !d.host.startsWith('[') ? `[${d.host}]` : d.host) : '')

export function TemplateEditor({ canWrite, canRules }: { canWrite: boolean; canRules: boolean }) {
  const { id = 'new' } = useParams()
  const isNew = id === 'new'
  const navigate = useNavigate()
  const queryClient = useQueryClient()
  const loaded = useQuery({ queryKey: ['template', id], queryFn: () => api.get<Template>(`/templates/${id}`), enabled: !isNew })
  const devices = useQuery({ queryKey: ['devices'], queryFn: () => api.get<Device[]>('/devices') })
  const groups = useQuery({ queryKey: ['groups'], queryFn: () => api.get<DeviceGroup[]>('/groups') })
  const oids = useQuery({ queryKey: ['custom-oids'], queryFn: () => api.get<CustomOid[]>('/custom-oids') })
  const rules = useQuery({ queryKey: ['alert-rules'], queryFn: () => api.get<AlertRule[]>('/alert-rules'), enabled: !isNew })
  const [name, setName] = useState('')
  const [description, setDescription] = useState('')
  const [deviceIds, setDeviceIds] = useState<string[]>([])
  const [groupIds, setGroupIds] = useState<string[]>([])
  const [oidIds, setOidIds] = useState<string[]>([])
  const [srcs, setSrcs] = useState<SourceDraft[]>([])
  const [vars, setVars] = useState<Variable[]>([])
  const [filter, setFilter] = useState('')
  const [editing, setEditing] = useState<{ index: number; draft: SourceDraft } | null>(null)
  const [tryOn, setTryOn] = useState('')
  const [deleting, setDeleting] = useState(false)
  const [saved, setSaved] = useState(false)
  usePageTitle(isNew ? 'Add template' : loaded.data?.name ?? 'Template')
  useEffect(() => {
    const t = loaded.data
    if (!t) return
    setName(t.name); setDescription(t.description); setDeviceIds(t.device_ids); setGroupIds(t.group_ids); setOidIds(t.custom_oid_ids)
    setSrcs(t.sources.map(draftOf)); setVars(t.variables)
  }, [loaded.data])
  const save = useMutation({
    mutationFn: () => {
      const body = { name, description, device_ids: deviceIds, group_ids: groupIds, custom_oid_ids: oidIds, sources: srcs.map(sourceBody), variables: vars.filter(v => v.name.trim() || v.value.trim()) }
      return isNew ? api.post<{ id: string }>('/templates', body) : api.put<{ id: string }>(`/templates/${id}`, body)
    },
    onSuccess: r => {
      queryClient.invalidateQueries({ queryKey: ['templates'] })
      queryClient.invalidateQueries({ queryKey: ['template', r.id] })
      queryClient.invalidateQueries({ queryKey: ['metric-sources'] })
      setSaved(true)
      if (isNew) navigate(`/devices/templates/${r.id}`, { replace: true })
    },
  })
  const remove = useMutation({
    mutationFn: () => api.delete(`/templates/${id}`),
    onSuccess: () => { queryClient.invalidateQueries({ queryKey: ['templates'] }); queryClient.invalidateQueries({ queryKey: ['alert-rules'] }); navigate('/devices/templates') },
  })
  const exportIt = useMutation({ mutationFn: () => download(id) })
  const tryIt = useMutation({
    mutationFn: (f: SourceDraft) => {
      const device = devices.data?.find(d => d.id === tryOn)
      return api.post<{ readings: Reading[]; problems: string[] }>('/metric-sources/try', { ...sourceBody(f), id: '', keep_headers: false, device_id: tryOn, url: f.url.replaceAll('{host}', hostOf(device)) })
    },
  })
  const chosen = useMemo(() => new Set(deviceIds), [deviceIds])
  const shown = (devices.data ?? []).filter(d => !filter || `${deviceName(d)} ${d.host}`.toLowerCase().includes(filter.toLowerCase()))
  const viaGroups = useMemo(() => {
    const ids = new Set<string>()
    for (const g of groups.data ?? []) if (groupIds.includes(g.id)) g.devices.forEach(d => ids.add(d))
    return ids
  }, [groups.data, groupIds])
  const covered = new Set([...deviceIds, ...viaGroups]).size
  const mine = (rules.data ?? []).filter(r => r.template_id === id)
  const submit = (e: FormEvent) => { e.preventDefault(); setSaved(false); save.mutate() }
  const change = <T,>(set: (v: T) => void) => (v: T) => { setSaved(false); set(v) }
  if (!isNew && loaded.isError) return <div className="notice" role="alert">{loaded.error.message}</div>
  if (!isNew && !loaded.data) return <p className="dim">Loading…</p>
  const disabled = !canWrite
  return (
    <>
    <form className="template-editor" onSubmit={submit}>
      <div className="head">
        <h1>{isNew ? 'Add template' : name || 'Template'}<span className="sub">{covered ? `Applies to ${plural(covered, 'device', 'devices')}.` : 'Not linked to any device yet.'} A device's own field still wins over a variable here.</span></h1>
        <div className="head-actions">
          {!isNew && <button type="button" className="btn" disabled={exportIt.isPending} onClick={() => exportIt.mutate()}><Download size={15} aria-hidden="true" /> Export</button>}
          {canWrite && <button className="btn primary" disabled={save.isPending}>{isNew ? 'Add template' : save.isPending ? 'Saving…' : 'Save template'}</button>}
        </div>
      </div>
      {save.isError && <div className="flash" role="alert">{save.error.message}</div>}
      {exportIt.isError && <div className="flash" role="alert">{exportIt.error.message}</div>}
      {saved && !save.isPending && <p className="dim" role="status">Applied to its devices. New sources are read within a minute.</p>}

      <section className="panel">
        <h2 className="panel-title">About</h2>
        <div className="row even">
          <label className="field">Name<input className="input" required maxLength={80} disabled={disabled} placeholder="Branch office router" value={name} onChange={e => change(setName)(e.target.value)} /></label>
          <label className="field">What it is for <span className="hint">Optional.</span><input className="input" maxLength={500} disabled={disabled} value={description} onChange={e => change(setDescription)(e.target.value)} /></label>
        </div>
      </section>

      <section className="panel">
        <h2 className="panel-title">Applies to</h2>
        {(groups.data?.length ?? 0) > 0 && (
          <fieldset className="template-groups">
            <legend>Groups <small className="dim">Devices that join a group get the template within a minute; those that leave lose it.</small></legend>
            {groups.data!.map(g => (
              <label key={g.id} className="check"><input type="checkbox" disabled={disabled} checked={groupIds.includes(g.id)} onChange={() => change(setGroupIds)(groupIds.includes(g.id) ? groupIds.filter(x => x !== g.id) : [...groupIds, g.id])} /> {g.name} <small className="dim">{plural(g.devices.length, 'device', 'devices')}</small></label>
            ))}
          </fieldset>
        )}
        <fieldset className="oid-devices">
          <legend>Devices <small className="dim">{count(deviceIds.length)} chosen{viaGroups.size ? `, ${count(viaGroups.size)} more through groups` : ''}</small></legend>
          <div className="oid-devices-tools">
            <input className="input compact" type="search" placeholder="Find a device" aria-label="Find a device" value={filter} onChange={e => setFilter(e.target.value)} />
          </div>
          <div className="oid-device-list">
            {shown.map(d => (
              <label key={d.id} className="check">
                <input type="checkbox" disabled={disabled} checked={chosen.has(d.id)} onChange={() => change(setDeviceIds)(chosen.has(d.id) ? deviceIds.filter(x => x !== d.id) : [...deviceIds, d.id])} />
                {deviceName(d)} <small className="dim">{viaGroups.has(d.id) && !chosen.has(d.id) ? 'through a group' : d.host}</small>
              </label>
            ))}
            {shown.length === 0 && <p className="dim">No device matches.</p>}
          </div>
        </fieldset>
      </section>

      <section className="panel">
        <h2 className="panel-title">Custom OIDs <span className="dim panel-note">Read over SNMP from each device. Add new ones under <Link to="/devices/custom-oids">Custom OIDs</Link>.</span></h2>
        {(oids.data?.length ?? 0) === 0 ? <p className="dim">No custom OIDs yet.</p> : (
          <div className="template-checks">
            {oids.data!.map(o => (
              <label key={o.id} className="check"><input type="checkbox" disabled={disabled} checked={oidIds.includes(o.id)} onChange={() => change(setOidIds)(oidIds.includes(o.id) ? oidIds.filter(x => x !== o.id) : [...oidIds, o.id])} /> {o.name} <small className="dim mono">{o.oid}</small></label>
            ))}
          </div>
        )}
      </section>

      <section className="panel">
        <h2 className="panel-title">Custom metric sources <span className="dim panel-note">Each device gets its own copy, with <code>{'{host}'}</code> in the address replaced by its address.</span></h2>
        {srcs.length === 0 && <p className="dim">No sources yet.</p>}
        {srcs.length > 0 && (
          <ul className="template-rows">
            {srcs.map((s, i) => (
              <li key={s.id || i}>
                <div><strong>{s.name || 'Unnamed'}</strong><small className="dim mono">{s.kind === 'json' ? 'JSON' : 'Prometheus'} from {s.url}</small></div>
                {canWrite && <button type="button" className="btn small" onClick={() => { setEditing({ index: i, draft: s }); tryIt.reset() }}>Edit</button>}
                {canWrite && <button type="button" className="btn small danger" aria-label={`Remove ${s.name}`} onClick={() => change(setSrcs)(srcs.filter((_, k) => k !== i))}><Trash2 size={14} aria-hidden="true" /></button>}
              </li>
            ))}
          </ul>
        )}
        {canWrite && <button type="button" className="btn small" onClick={() => { setEditing({ index: -1, draft: blankSource() }); tryIt.reset() }}><Plus size={14} aria-hidden="true" /> Add a source</button>}
      </section>

      <section className="panel">
        <h2 className="panel-title">Variables <span className="dim panel-note">Values for <code>{'{$NAME}'}</code> in alert rules, on this template's devices. A device's own field of that name wins; the defaults under <Link to="/alerts/variables">Alerts, Variables</Link> come last.</span></h2>
        {vars.map((v, i) => (
          <div className="template-var" key={i}>
            <input className="input mono" aria-label={`Variable ${i + 1}: name`} disabled={disabled} placeholder="CPU_HIGH" value={v.name} onChange={e => change(setVars)(vars.map((x, k) => (k === i ? { ...x, name: e.target.value.toUpperCase() } : x)))} />
            <input className="input" aria-label={`Variable ${i + 1}: value`} disabled={disabled} placeholder="90" value={v.value} onChange={e => change(setVars)(vars.map((x, k) => (k === i ? { ...x, value: e.target.value } : x)))} />
            {canWrite && <button type="button" className="btn small danger" aria-label={`Remove variable ${i + 1}`} onClick={() => change(setVars)(vars.filter((_, k) => k !== i))}><Trash2 size={14} aria-hidden="true" /></button>}
          </div>
        ))}
        {canWrite && <button type="button" className="btn small" onClick={() => change(setVars)([...vars, { name: '', value: '' }])}><Plus size={14} aria-hidden="true" /> Add a variable</button>}
      </section>

      <section className="panel">
        <h2 className="panel-title">Alert rules <span className="dim panel-note">They cover only this template's devices.</span></h2>
        {isNew ? <p className="dim">Add the template first, then its rules.</p> : (
          <>
            {mine.length === 0 && <p className="dim">No rules yet.</p>}
            {mine.length > 0 && (
              <ul className="template-rows">
                {mine.map(r => (
                  <li key={r.id}>
                    <div><Link to={`/alerts/checkers/${r.id}`}><strong>{r.name}</strong></Link><small className="dim mono">{r.entity_type}: {r.conditions.map(c => `${c.metric} ${c.op} ${c.value}`).join(r.match_all ? ' and ' : ' or ')}</small></div>
                    {!r.enabled && <span className="flag off">Off</span>}
                  </li>
                ))}
              </ul>
            )}
            {canRules && <Link className="btn small" to={`/alerts/checkers/new?template=${id}`}><Plus size={14} aria-hidden="true" /> Add a rule</Link>}
          </>
        )}
      </section>

      {canWrite && !isNew && (
        <div className="template-danger">
          <button type="button" className="btn danger" onClick={() => setDeleting(true)}>Delete template</button>
        </div>
      )}
    </form>

      <Drawer wide open={!!editing} onClose={() => setEditing(null)} title={editing?.index === -1 ? 'Add a source' : editing?.draft.name || 'Source'}
        sub="Read on a schedule from each of the template's devices."
        onSubmit={() => {
          if (!editing) return
          change(setSrcs)(editing.index === -1 ? [...srcs, editing.draft] : srcs.map((s, k) => (k === editing.index ? editing.draft : s)))
          setEditing(null)
        }}
        footer={<>
          <button className="btn primary">{editing?.index === -1 ? 'Add source' : 'Keep changes'}</button>
          <button type="button" className="btn" disabled={!tryOn || tryIt.isPending} onClick={() => editing && tryIt.mutate(editing.draft)}>{tryIt.isPending ? 'Reading…' : 'Try it'}</button>
          <button type="button" className="btn" onClick={() => setEditing(null)}>Cancel</button>
        </>}>
        {editing && (
          <>
            <label className="field">Name <span className="hint">Measures appear as “{editing.draft.name || 'Name'}: value”, which rules can match by name.</span>
              <input className="input" required maxLength={80} placeholder="Node exporter" value={editing.draft.name} onChange={e => setEditing({ ...editing, draft: { ...editing.draft, name: e.target.value } })} /></label>
            <SourceFields template form={editing.draft} set={c => setEditing(cur => (cur ? { ...cur, draft: { ...cur.draft, ...c } } : cur))} />
            <label className="field">Try it on <span className="hint">Reads it once from this device's address, to check the address and what it keeps. The template still has to be saved.</span>
              <select className="input" value={tryOn} onChange={e => setTryOn(e.target.value)}>
                <option value="">Choose a device…</option>
                {(devices.data ?? []).map(d => <option key={d.id} value={d.id}>{deviceName(d)}</option>)}
              </select></label>
            {tryIt.isError && <div className="flash" role="alert">{tryIt.error.message}</div>}
            {tryIt.data && (
              <section className="source-try" role="status">
                <h3>Read just now: {plural(tryIt.data.readings.length, 'value', 'values')}.</h3>
                {tryIt.data.problems.map(p => <p key={p} className="flash">{p}</p>)}
                {tryIt.data.readings.length > 0 && (
                  <div className="tbl"><table>
                    <thead><tr><th>Name</th><th className="num">Value</th></tr></thead>
                    <tbody>{tryIt.data.readings.slice(0, 30).map(r => <tr key={r.key}><td className="mono">{r.name}</td><td className="num">{r.value == null ? <Status kind="off">{r.text || 'empty'}</Status> : `${r.value}${r.unit ? ` ${r.unit}` : ''}`}</td></tr>)}</tbody>
                  </table></div>
                )}
              </section>
            )}
          </>
        )}
      </Drawer>
      <Confirm open={deleting} title={`Delete ${name}?`} body={`Its ${plural(mine.length, 'alert rule', 'alert rules')} go with it, and its devices lose its sources and custom OIDs. The custom OIDs themselves stay, under Custom OIDs.`} confirm="Delete template" busy={remove.isPending} onConfirm={() => remove.mutate()} onCancel={() => setDeleting(false)} />
    </>
  )
}
