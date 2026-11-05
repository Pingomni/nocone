import { useQuery } from '@tanstack/react-query'
import { Settings2, X } from 'lucide-react'
import { useEffect, useRef, useState, type FormEvent } from 'react'
import ReactGridLayout, { useContainerWidth, verticalCompactor, type Layout } from 'react-grid-layout'
import 'react-grid-layout/css/styles.css'
import { RANGES, type Range } from '../charts/RangeSelect'
import { api } from '../lib/api'
import type { Device, Entity, Port } from '../lib/types'
import { WIDGETS, type Field, type Placed, type WidgetType } from './catalog'
import { WidgetBody } from './widgets'

const GROUPS = ['Overview', 'Status', 'Graphs', 'Rankings', 'Alerts', 'Logs', 'Other'] as const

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

export function WidgetSettings({ type, placed, onSave, onClose }: { type: WidgetType; placed: Placed; onSave: (config: Record<string, string>) => void; onClose: () => void }) {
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

export function AddWidget({ onAdd, onClose, title = 'Add a widget' }: { onAdd: (key: string) => void; onClose: () => void; title?: string }) {
  const ref = useRef<HTMLDialogElement>(null)
  useEffect(() => { ref.current?.showModal() }, [])
  return (
    <dialog ref={ref} onCancel={onClose} onClose={onClose} className="add-widget">
      <div className="add-widget-head"><h2>{title}</h2><button type="button" className="icon-button" aria-label="Close" onClick={onClose}><X size={18} aria-hidden="true" /></button></div>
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

// A page of modules: arranged by dragging and resizing while editing, and stacked on a narrow screen.
export function ModuleGrid({ placed, hidden = [], range, editing, dense, onChange, onSettings }: { placed: Placed[]; hidden?: string[]; range: Range; editing: boolean; dense?: boolean; onChange: (next: Placed[]) => void; onSettings: (id: string) => void }) {
  const { width, containerRef, mounted } = useContainerWidth()
  const narrow = width > 0 && width < 900
  // An open foldable or a small tablet: wide enough for two modules side by side, not for the
  // desktop arrangement. A phone, or a folded one, gets a single column.
  const twoColumns = narrow && width >= 560
  const showing = placed.filter(p => !hidden.includes(p.widget))
  const stacked = [...showing].sort((a, b) => a.y - b.y || a.x - b.x)
  let next = 0
  const columns = [0, 0]
  const layout: Layout = twoColumns
    ? stacked.map(p => {
        // Wide modules keep the whole width; the rest fill whichever column is shorter, in reading order.
        if (p.w >= 5) {
          const y = Math.max(...columns)
          columns[0] = columns[1] = y + p.h
          return { i: p.id, x: 0, y, w: 12, h: p.h, minW: 2, minH: 2 }
        }
        const col = columns[1] < columns[0] ? 1 : 0
        const item = { i: p.id, x: col * 6, y: columns[col], w: 6, h: p.h, minW: 2, minH: 2 }
        columns[col] += p.h
        return item
      })
    : narrow
    ? stacked.map(p => {
        const h = WIDGETS[p.widget]?.narrowH ?? p.h
        const item = { i: p.id, x: 0, y: next, w: 12, h, minW: 2, minH: 2 }
        next += h
        return item
      })
    : showing.map(p => ({ i: p.id, x: p.x, y: p.y, w: p.w, h: p.h, minW: 2, minH: 2 }))
  return (
    <div ref={containerRef as React.Ref<HTMLDivElement>}>
      {mounted && width > 0 && (
        <ReactGridLayout
          width={width}
          layout={layout}
          gridConfig={{ cols: 12, rowHeight: 30, margin: dense ? [6, 6] : [12, 12], containerPadding: [0, 0] }}
          dragConfig={{ enabled: editing && !narrow, handle: '.card-head', cancel: 'button' }}
          resizeConfig={{ enabled: editing && !narrow, handles: ['se'] }}
          onLayoutChange={moved => {
            if (narrow || !editing) return
            const merged = placed.map(p => {
              const found = moved.find(n => n.i === p.id)
              return found ? { ...p, x: found.x, y: found.y, w: found.w, h: found.h } : p
            })
            if (JSON.stringify(merged) !== JSON.stringify(placed)) onChange(merged)
          }}
          compactor={verticalCompactor}
        >
          {showing.map(p => {
            const type = WIDGETS[p.widget]
            const title = p.config?.title || type?.title || (p.widget === 'ports' ? 'Busiest ports' : p.widget === 'down' ? 'Devices down' : p.widget)
            return (
              <div key={p.id}>
                <section className={`card widget widget-${p.widget}${type?.bare ? ' bare' : ''}${editing ? ' editing' : ''}`}>
                  <div className="card-head" style={editing ? { cursor: 'grab' } : undefined}>
                    <h2>{type?.bare ? type.title : title}</h2>
                    {type?.headNote && !editing && <span className="note">{type.headNote}</span>}
                    {editing && (
                      <span className="widget-actions">
                        {type && (!type.bare || type.fields?.length) && <button type="button" className="icon-button" aria-label={`Settings for ${title}`} onClick={() => onSettings(p.id)}><Settings2 size={15} aria-hidden="true" /></button>}
                        <button type="button" className="icon-button" aria-label={`Remove ${title}`} onClick={() => onChange(placed.filter(x => x.id !== p.id))}><X size={15} aria-hidden="true" /></button>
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
  )
}
