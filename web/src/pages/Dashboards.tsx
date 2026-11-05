import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Copy, Expand, Pencil, Plus, Rows3, Share2, Trash2, Tv } from 'lucide-react'
import { useCallback, useEffect, useRef, useState } from 'react'
import { Link, useSearchParams } from 'react-router-dom'
import { RangeSelect, type Range } from '../charts/RangeSelect'
import { Confirm, usePageTitle } from '../components/ui'
import { TEMPLATES, WIDGETS, type Placed } from '../dashboard/catalog'
import { AckContext, RefreshContext } from '../dashboard/live'
import { AddWidget, firstFreeSpot, ModuleGrid, WidgetSettings } from '../dashboard/ModuleGrid'
import { api } from '../lib/api'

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

export function Dashboards({ canAck = false }: { canAck?: boolean }) {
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
  // Compact packs more onto a screen: smaller gaps and padding, for a wall or a busy dashboard.
  const [dense, setDense] = useState<boolean>(() => loadChoice<number>('nocone.dashboard.dense', 0) === 1)
  const [fullscreen, setFullscreen] = useState(false)
  const screen = useRef<HTMLDivElement>(null)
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
  const placed = active?.layout ?? []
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
          <button type="button" className="btn" aria-pressed={dense} title="Smaller gaps and padding, so more fits on a screen" onClick={() => { setDense(!dense); saveChoice('nocone.dashboard.dense', dense ? 0 : 1) }}><Rows3 size={15} aria-hidden="true" /> Compact</button>
          <button type="button" className="btn" onClick={enterFullscreen}><Expand size={15} aria-hidden="true" /> Full screen</button>
          <Link className="btn" to="/wall" title="A large, high-contrast status screen for a TV in the operations room"><Tv size={15} aria-hidden="true" /> Wall screen</Link>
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
      <div className={`dash-screen${fullscreen ? ' full' : ''}${isEditing ? ' editing' : ''}${dense ? ' dense' : ''}`} ref={screen}>
        {fullscreen && active && <div className="dash-wall-title">{active.name}</div>}
        <AckContext.Provider value={canAck}><RefreshContext.Provider value={refresh}>
          {active && placed.length === 0 && <div className="card empty"><h2>This dashboard is empty</h2>{canEdit && <button type="button" className="btn primary" onClick={() => { setEditing(true); setAdding(true) }}>Add a widget</button>}</div>}
          {active && placed.length > 0 && <ModuleGrid key={active.id} placed={placed} range={range} editing={isEditing} dense={dense} onChange={layout => change({ ...active, layout })} onSettings={setSettingsFor} />}
        </RefreshContext.Provider></AckContext.Provider>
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
