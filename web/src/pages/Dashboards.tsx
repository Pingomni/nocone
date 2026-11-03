import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Copy, Expand, Pencil, Plus, Settings2, Share2, Trash2, X } from 'lucide-react'
import { useCallback, useEffect, useRef, useState, type FormEvent } from 'react'
import ReactGridLayout, { useContainerWidth, verticalCompactor, type Layout } from 'react-grid-layout'
import 'react-grid-layout/css/styles.css'
import { useSearchParams } from 'react-router-dom'
import { RangeSelect, RANGES, type Range } from '../charts/RangeSelect'
import { Confirm, usePageTitle } from '../components/ui'
import { TEMPLATES, WIDGETS, type Field, type Placed, type WidgetType } from '../dashboard/catalog'
import { RefreshContext, WidgetBody } from '../dashboard/widgets'
import { api } from '../lib/api'
import type { Device, Entity, Port } from '../lib/types'

interface Dashboard {
  id: string
  name: string
  shared: boolean
  owner: string
  mine: boolean
  can_edit: boolean
  layout: Placed[]
}

const REFRESH: [number, string][] = [[15_000, 'Every 15 s'], [30_000, 'Every 30 s'], [60_000, 'Every minute'], [300_000, 'Every 5 min']]
const ROTATE: [number, string][] = [[0, "Don't rotate"], [30, 'Next every 30 s'], [60, 'Next every minute'], [300, 'Next every 5 min']]
const GROUPS = ['Status', 'Graphs', 'Rankings', 'Alerts', 'Logs', 'Other'] as const

// The highest place a new widget fits without moving anything, so that gaps get used.
export function firstFreeSpot(placed: Pick<Placed, 'x' | 'y' | 'w' | 'h'>[], w: number, h: number): { x: number; y: number } {
  const bottom = placed.reduce((m, p) => Math.max(m, p.y + p.h), 0)
  for (let y = 0; y <= bottom; y++) {
    for (let x = 0; x + w <= 12; x++) {
      if (!placed.some(p => x < p.x + p.w && p.x < x + w && y < p.y + p.h && p.y < y + h)) return { x, y }
    }
  }
  return { x: 0, y: bottom }
}

const withIds = (layout: Omit<Placed, 'id'>[]): Placed[] => layout.map(w => ({ ...w, id: crypto.randomUUID() }))

function loadChoice<T extends string | number>(key: string, fallback: T): T {
  try {
    const saved = localStorage.getItem(key)
    if (saved == null) return fallback
    return (typeof fallback === 'number' ? Number(saved) : saved) as T
  } catch {
    return fallback
  }
}

function saveChoice(key: string, value: string | number) {
  try {
    localStorage.setItem(key, String(value))
  } catch {
    // It's only a convenience, so it's fine if this browser won't keep it.
  }
}

// One setting of a widget. Device, port and reading choices come from what's being monitored.
function FieldInput({ field, config, onChange }: { field: Field; config: Record<string, string>; onChange: (key: string, value: string) => void }) {
  const value = config[field.key] ?? ''
  const device = config.device
  const devices = useQuery({ queryKey: ['devices'], queryFn: () => api.get<Device[]>('/devices?limit=5000'), enabled: field.type === 'device' })
  const ports = useQuery({ queryKey: ['device-ports', device], queryFn: () => api.get<Port[]>(`/devices/${device}/ports`), enabled: field.type === 'port' && !!device })
  const entities = useQuery({ queryKey: ['device-entities', device], queryFn: () => api.get<Entity[]>(`/devices/${device}/entities`), enabled: field.type === 'sensor' && !!device })
  const label = field.label
  switch (field.type) {
    case 'device':
      return <label className="field">{label}<select className="input" required={field.required} value={value} onChange={e => onChange(field.key, e.target.value)}><option value="">Choose…</option>{devices.data?.map(d => <option key={d.id} value={d.id}>{d.display_name || d.sys_name || d.host}</option>)}</select></label>
    case 'port':
      return <label className="field">{label}<select className="input" required={field.required} disabled={!device} value={value} onChange={e => onChange(field.key, e.target.value)}><option value="">{device ? 'Choose…' : 'Choose a device first'}</option>{[...(ports.data ?? [])].sort((a, b) => a.if_index - b.if_index).map(p => <option key={p.id} value={p.id}>{p.name}{p.alias ? ` (${p.alias})` : ''}</option>)}</select></label>
    case 'sensor':
      return <label className="field">{label}<select className="input" required={field.required} disabled={!device} value={value} onChange={e => onChange(field.key, e.target.value)}><option value="">{device ? 'Choose…' : 'Choose a device first'}</option>{entities.data?.filter(e => e.value != null).map(e => <option key={e.id} value={e.id}>{e.name}</option>)}</select></label>
    case 'select':
      return <label className="field">{label}<select className="input" value={value} onChange={e => onChange(field.key, e.target.value)}>{field.options?.map(([k, text]) => <option key={k} value={k}>{text}</option>)}</select></label>
    case 'range':
      return <label className="field">{label}<select className="input" value={value} onChange={e => onChange(field.key, e.target.value)}><option value="">Same as the dashboard</option>{RANGES.map(r => <option key={r} value={r}>{r}</option>)}</select></label>
    case 'number':
      return <label className="field">{label}<input className="input" type="number" min={1} max={100} placeholder={field.placeholder} value={value} onChange={e => onChange(field.key, e.target.value)} /></label>
    case 'textarea':
      return <label className="field">{label}<textarea className="input" rows={5} maxLength={2000} value={value} onChange={e => onChange(field.key, e.target.value)} /></label>
    default:
      return <label className="field">{label}<input className="input" maxLength={200} value={value} onChange={e => onChange(field.key, e.target.value)} /></label>
  }
}

function WidgetSettings({ type, placed, onSave, onClose }: { type: WidgetType; placed: Placed; onSave: (config: Record<string, string>) => void; onClose: () => void }) {
  const ref = useRef<HTMLDialogElement>(null)
  const [config, setConfig] = useState<Record<string, string>>({ ...(type.fields?.reduce<Record<string, string>>((all, f) => { if (f.type === 'select' && f.options?.length) all[f.key] = f.options[0][0]; return all }, {})), ...placed.config })
  useEffect(() => { ref.current?.showModal() }, [])
  function change(key: string, value: string) {
    setConfig(c => {
      const next = { ...c, [key]: value }
      if (key === 'device') { delete next.port; delete next.sensor }
      return next
    })
  }
  function submit(event: FormEvent) {
    event.preventDefault()
    onSave(config)
  }
  return (
    <dialog ref={ref} onCancel={onClose} onClose={onClose} className="widget-settings">
      <form className="form" onSubmit={submit}>
        <h2>{type.title}</h2>
        <label className="field">Title <span className="hint">Optional.</span><input className="input" maxLength={80} placeholder={type.title} value={config.title ?? ''} onChange={e => change('title', e.target.value)} /></label>
        {type.fields?.map(f => <FieldInput key={f.key} field={f} config={config} onChange={change} />)}
        <div className="form-actions">
          <button className="btn primary">Save</button>
          <button type="button" className="btn" onClick={onClose}>Cancel</button>
        </div>
      </form>
    </dialog>
  )
}

function AddWidget({ onAdd, onClose }: { onAdd: (key: string) => void; onClose: () => void }) {
  const ref = useRef<HTMLDialogElement>(null)
  useEffect(() => { ref.current?.showModal() }, [])
  return (
    <dialog ref={ref} onCancel={onClose} onClose={onClose} className="add-widget">
      <div className="add-widget-head"><h2>Add a widget</h2><button type="button" className="icon-button" aria-label="Close" onClick={onClose}><X size={18} aria-hidden="true" /></button></div>
      {GROUPS.map(group => (
        <section key={group}>
          <h3>{group}</h3>
          <div className="widget-picks">
            {Object.entries(WIDGETS).filter(([, w]) => w.group === group).map(([key, w]) => (
              <button type="button" className="widget-pick" key={key} onClick={() => onAdd(key)}>
                <w.icon size={18} aria-hidden="true" />
                <span><strong>{w.title}</strong><small>{w.note}</small></span>
              </button>
            ))}
          </div>
        </section>
      ))}
    </dialog>
  )
}

function NewDashboard({ onCreate, onClose, busy, error }: { onCreate: (name: string, template: string) => void; onClose: () => void; busy: boolean; error?: string }) {
  const ref = useRef<HTMLDialogElement>(null)
  const [name, setName] = useState('')
  const [template, setTemplate] = useState('overview')
  useEffect(() => { ref.current?.showModal() }, [])
  return (
    <dialog ref={ref} onCancel={onClose} onClose={onClose}>
      <form className="form" onSubmit={e => { e.preventDefault(); onCreate(name, template) }}>
        <h2>New dashboard</h2>
        {error && <div className="flash" role="alert">{error}</div>}
        <label className="field">Name<input className="input" required maxLength={80} autoFocus value={name} onChange={e => setName(e.target.value)} /></label>
        <fieldset className="template-picks">
          <legend>Start from</legend>
          {TEMPLATES.map(t => (
            <label key={t.key} className="template-pick"><input type="radio" name="template" checked={template === t.key} onChange={() => setTemplate(t.key)} /><span><strong>{t.name}</strong><small>{t.note}</small></span></label>
          ))}
        </fieldset>
        <div className="form-actions"><button className="btn primary" disabled={busy}>Create</button><button type="button" className="btn" onClick={onClose}>Cancel</button></div>
      </form>
    </dialog>
  )
}

export function Dashboards() {
  const queryClient = useQueryClient()
  const [params, setParams] = useSearchParams()
  const list = useQuery({ queryKey: ['dashboards'], queryFn: () => api.get<Dashboard[]>('/dashboards'), refetchOnWindowFocus: false })
  const [drafts, setDrafts] = useState<Record<string, Dashboard>>({})
  const [editing, setEditing] = useState(false)
  const [adding, setAdding] = useState(false)
  const [creating, setCreating] = useState(false)
  const [settingsFor, setSettingsFor] = useState<string | null>(null)
  const [deleting, setDeleting] = useState(false)
  const [range, setRangeState] = useState<Range>(() => loadChoice('nocone.dashboard.range', '1h'))
  const [refresh, setRefreshState] = useState<number>(() => loadChoice('nocone.dashboard.refresh', 30_000))
  const [rotate, setRotateState] = useState<number>(() => loadChoice('nocone.dashboard.rotate', 0))
  const [fullscreen, setFullscreen] = useState(false)
  const screen = useRef<HTMLDivElement>(null)
  const { width, containerRef, mounted } = useContainerWidth()
  const dashboards = (list.data ?? []).map(d => drafts[d.id] ?? d)
  const active = dashboards.find(d => d.id === params.get('d')) ?? dashboards[0]
  usePageTitle(active?.name ?? 'Dashboards')
  const refreshList = () => queryClient.invalidateQueries({ queryKey: ['dashboards'] })

  const save = useMutation({ mutationFn: (d: Dashboard) => api.put(`/dashboards/${d.id}`, { name: d.name, shared: d.shared, layout: d.layout }) })
  const timer = useRef<number | undefined>(undefined)
  const pending = useRef<Dashboard | null>(null)
  const saveMutate = save.mutate
  const flush = useCallback(() => {
    window.clearTimeout(timer.current)
    if (pending.current) saveMutate(pending.current)
    pending.current = null
  }, [saveMutate])
  useEffect(() => flush, [flush])
  function change(next: Dashboard) {
    setDrafts(all => ({ ...all, [next.id]: next }))
    pending.current = next
    window.clearTimeout(timer.current)
    timer.current = window.setTimeout(flush, 500)
  }

  const create = useMutation({
    mutationFn: (body: { name: string; layout: Placed[]; shared?: boolean }) => api.post<{ id: string }>('/dashboards', body),
    onSuccess: result => { setCreating(false); refreshList(); setParams({ d: result.id }) },
  })
  const createMutate = create.mutate
  const remove = useMutation({
    mutationFn: (id: string) => api.delete(`/dashboards/${id}`),
    onSuccess: () => { setDeleting(false); setEditing(false); setParams({}); refreshList() },
    onError: () => setDeleting(false),
  })
  // Someone with no dashboards yet starts with a useful one rather than an empty page.
  const seeded = useRef(false)
  useEffect(() => {
    if (list.data?.length === 0 && !seeded.current) {
      seeded.current = true
      createMutate({ name: 'My dashboard', layout: withIds(TEMPLATES[0].layout) })
    }
  }, [list.data, createMutate])

  useEffect(() => {
    const onChange = () => setFullscreen(document.fullscreenElement === screen.current && !!document.fullscreenElement)
    document.addEventListener('fullscreenchange', onChange)
    return () => document.removeEventListener('fullscreenchange', onChange)
  }, [])
  // On a wall screen, it moves through the dashboards by itself.
  const order = dashboards.map(d => d.id).join(',')
  const activeId = active?.id
  useEffect(() => {
    if (!fullscreen || !rotate) return
    const ids = order.split(',')
    if (ids.length < 2) return
    const interval = window.setInterval(() => {
      setParams(current => {
        const at = ids.indexOf(current.get('d') ?? activeId ?? '')
        return { d: ids[(at + 1) % ids.length] }
      }, { replace: true })
    }, rotate * 1000)
    return () => window.clearInterval(interval)
  }, [fullscreen, rotate, order, activeId, setParams])

  const canEdit = !!active?.can_edit
  const isEditing = editing && canEdit && !fullscreen
  const narrow = width > 0 && width < 900
  const placed = active?.layout ?? []
  const layout: Layout = (narrow ? placed.map((p, i) => ({ ...p, x: 0, y: i * 10, w: 12 })) : placed).map(p => ({ i: p.id, x: p.x, y: p.y, w: p.w, h: p.h, minW: 2, minH: 3 }))
  function addWidget(key: string) {
    if (!active) return
    const type = WIDGETS[key]
    const widget: Placed = { id: crypto.randomUUID(), widget: key, ...firstFreeSpot(placed, type.w, type.h), w: type.w, h: type.h, config: {} }
    change({ ...active, layout: [...placed, widget] })
    setAdding(false)
    if (type.fields?.length) setSettingsFor(widget.id)
  }
  const settingsWidget = placed.find(p => p.id === settingsFor)
  function enterFullscreen() {
    flush()
    setEditing(false)
    screen.current?.requestFullscreen?.()
  }
  if (list.isError) return <div className="notice" role="alert">{list.error.message}</div>
  return (
    <>
      <div className="head dash-head">
        <h1>Dashboards</h1>
        <div className="dash-controls">
          <RangeSelect value={range} onChange={r => { setRangeState(r); saveChoice('nocone.dashboard.range', r) }} />
          <select className="btn" aria-label="How often to refresh" value={refresh} onChange={e => { setRefreshState(Number(e.target.value)); saveChoice('nocone.dashboard.refresh', e.target.value) }}>
            {REFRESH.map(([ms, text]) => <option key={ms} value={ms}>{text}</option>)}
          </select>
          <select className="btn" aria-label="Rotate between dashboards when full screen" value={rotate} onChange={e => { setRotateState(Number(e.target.value)); saveChoice('nocone.dashboard.rotate', e.target.value) }}>
            {ROTATE.map(([s, text]) => <option key={s} value={s}>{text}</option>)}
          </select>
          <button type="button" className="btn" onClick={enterFullscreen}><Expand size={15} aria-hidden="true" /> Full screen</button>
        </div>
      </div>
      <nav className="dash-tabs" aria-label="Dashboards">
        {dashboards.map(d => (
          <button type="button" key={d.id} aria-current={d.id === active?.id ? 'page' : undefined} onClick={() => { flush(); setEditing(false); setParams({ d: d.id }) }}>
            {d.shared && <Share2 size={13} aria-label="Shared" />} {d.name}{!d.mine && <small> {d.owner}</small>}
          </button>
        ))}
        <button type="button" className="dash-new" onClick={() => setCreating(true)}><Plus size={14} aria-hidden="true" /> New</button>
        <span className="dash-tab-actions">
          {active && !canEdit && <button type="button" className="btn small" disabled={create.isPending} onClick={() => create.mutate({ name: `Copy of ${active.name}`.slice(0, 80), layout: withIds(active.layout) })}><Copy size={14} aria-hidden="true" /> Copy to mine</button>}
          {canEdit && (isEditing
            ? <button type="button" className="btn small primary" onClick={() => { flush(); setEditing(false) }}>Done</button>
            : <button type="button" className="btn small" onClick={() => setEditing(true)}><Pencil size={14} aria-hidden="true" /> Edit</button>)}
        </span>
      </nav>
      {save.isError && <div className="notice" role="alert">Your changes couldn't be saved: {save.error.message}</div>}
      {create.isError && !creating && <div className="notice" role="alert">{create.error.message}</div>}
      {remove.isError && <div className="notice" role="alert">{remove.error.message}</div>}
      {isEditing && active && (
        <div className="dash-editbar panel">
          <label className="dash-name">Name<input className="input compact" maxLength={80} value={active.name} onChange={e => change({ ...active, name: e.target.value })} onBlur={e => { if (!e.target.value.trim()) change({ ...active, name: 'Dashboard' }) }} /></label>
          <label className="check"><input type="checkbox" checked={active.shared} onChange={e => change({ ...active, shared: e.target.checked })} /> Share with everyone in my organization</label>
          <span className="dim">Drag a widget by its title, or its corner to resize.</span>
          <span className="dash-editbar-actions">
            <button type="button" className="btn small primary" onClick={() => setAdding(true)}><Plus size={14} aria-hidden="true" /> Add widget</button>
            <button type="button" className="btn small" disabled={create.isPending} onClick={() => { flush(); create.mutate({ name: `Copy of ${active.name}`.slice(0, 80), layout: withIds(active.layout) }) }}><Copy size={14} aria-hidden="true" /> Duplicate</button>
            <button type="button" className="btn small danger" onClick={() => setDeleting(true)}><Trash2 size={14} aria-hidden="true" /> Delete</button>
          </span>
        </div>
      )}
      <div className={`dash-screen${fullscreen ? ' full' : ''}${isEditing ? ' editing' : ''}`} ref={screen}>
        {fullscreen && active && <div className="dash-wall-title">{active.name}</div>}
        <RefreshContext.Provider value={refresh}>
          <div ref={containerRef as React.Ref<HTMLDivElement>}>
            {active && placed.length === 0 && <div className="card empty"><h2>This dashboard is empty</h2>{canEdit && <button type="button" className="btn primary" onClick={() => { setEditing(true); setAdding(true) }}>Add a widget</button>}</div>}
            {mounted && width > 0 && active && placed.length > 0 && (
              <ReactGridLayout
                key={active.id}
                width={width}
                layout={layout}
                gridConfig={{ cols: 12, rowHeight: 30, margin: [12, 12], containerPadding: [0, 0] }}
                dragConfig={{ enabled: isEditing && !narrow, handle: '.card-head', cancel: 'button' }}
                resizeConfig={{ enabled: isEditing && !narrow, handles: ['se'] }}
                onLayoutChange={next => {
                  if (narrow || !isEditing) return
                  const merged = placed.map(p => {
                    const found = next.find(n => n.i === p.id)
                    return found ? { ...p, x: found.x, y: found.y, w: found.w, h: found.h } : p
                  })
                  if (JSON.stringify(merged) !== JSON.stringify(placed)) change({ ...active, layout: merged })
                }}
                compactor={verticalCompactor}
              >
                {placed.map(p => {
                  const type = WIDGETS[p.widget]
                  const title = p.config?.title || type?.title || (p.widget === 'ports' ? 'Busiest ports' : p.widget === 'down' ? 'Devices down' : p.widget)
                  return (
                    <div key={p.id}>
                      <section className={`card widget widget-${p.widget}${isEditing ? ' editing' : ''}`}>
                        <div className="card-head" style={isEditing ? { cursor: 'grab' } : undefined}>
                          <h2>{title}</h2>
                          {isEditing && (
                            <span className="widget-actions">
                              {type && <button type="button" className="icon-button" aria-label={`Settings for ${title}`} onClick={() => setSettingsFor(p.id)}><Settings2 size={15} aria-hidden="true" /></button>}
                              <button type="button" className="icon-button" aria-label={`Remove ${title}`} onClick={() => change({ ...active, layout: placed.filter(x => x.id !== p.id) })}><X size={15} aria-hidden="true" /></button>
                            </span>
                          )}
                        </div>
                        <div className="widget-body"><WidgetBody type={p.widget} config={p.config ?? {}} range={range} /></div>
                      </section>
                    </div>
                  )
                })}
              </ReactGridLayout>
            )}
          </div>
        </RefreshContext.Provider>
      </div>
      {adding && <AddWidget onAdd={addWidget} onClose={() => setAdding(false)} />}
      {settingsWidget && WIDGETS[settingsWidget.widget] && active && (
        <WidgetSettings
          key={settingsWidget.id}
          type={WIDGETS[settingsWidget.widget]}
          placed={settingsWidget}
          onClose={() => setSettingsFor(null)}
          onSave={config => { change({ ...active, layout: placed.map(p => (p.id === settingsWidget.id ? { ...p, config } : p)) }); setSettingsFor(null) }}
        />
      )}
      {creating && <NewDashboard busy={create.isPending} error={create.error?.message} onClose={() => setCreating(false)} onCreate={(name, template) => create.mutate({ name, layout: withIds(TEMPLATES.find(t => t.key === template)?.layout ?? []) })} />}
      <Confirm open={deleting} title={`Delete ${active?.name}?`} body="This dashboard is removed for everyone who can see it." confirm="Delete dashboard" busy={remove.isPending} onConfirm={() => active && remove.mutate(active.id)} onCancel={() => setDeleting(false)} />
    </>
  )
}
