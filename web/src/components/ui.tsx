import { useEffect, useRef, type ReactNode, useSyncExternalStore } from 'react'
import { Link } from 'react-router-dom'
import { ago } from '../lib/format'
import type { Device, DeviceEvent, Port } from '../lib/types'
import { brandName } from '../lib/brand'

type Severity = 'good' | 'warning' | 'serious' | 'critical' | 'off'
const GLYPH: Record<Severity, string> = { good: '✓', warning: '!', serious: '!', critical: '×', off: '–' }

export function Status({ kind, children }: { kind: Severity; children: ReactNode }) {
  return <span className={`sev ${kind}`}><i aria-hidden="true">{GLYPH[kind]}</i>{children}</span>
}

export function DeviceStatus({ device }: { device: Device }) {
  if (device.status === 'up') return <Status kind="good">Up</Status>
  if (device.status === 'down') return <Status kind="critical">Down</Status>
  if (device.status === 'snmp_down') return <Status kind="warning">SNMP not answering</Status>
  if (device.collector_site) return <Status kind="off">Waiting for the collector at {device.collector_site}</Status>
  return <Status kind="off">Waiting for first poll</Status>
}

export function PortStatus({ port }: { port: Port }) {
  if (!port.admin_up) return <Status kind="off">Disabled</Status>
  return port.oper_up ? <Status kind="good">Up</Status> : <Status kind="critical">Down</Status>
}

export function Card({ title, note, action, className = '', children }: { title: string; note?: ReactNode; action?: ReactNode; className?: string; children: ReactNode }) {
  return (
    <section className={`card ${className}`}>
      <div className="card-head">
        <h2>{title}</h2>
        {note && <span className="note">{note}</span>}
        {action}
      </div>
      {children}
    </section>
  )
}

export function Tile({ label, value, unit, detail, visual, className = 's3' }: { label: string; value: ReactNode; unit?: string; detail?: ReactNode; visual?: ReactNode; className?: string }) {
  return (
    <section className={`card tile ${visual ? 'with-visual' : ''} ${className}`}>
      <div className="tile-text">
        <div className="label">{label}</div>
        <div className="value">{value}{unit && <small> {unit}</small>}</div>
        {detail && <div className="delta" title={typeof detail === 'string' ? detail : undefined}>{detail}</div>}
      </div>
      {visual && <div className="tile-visual">{visual}</div>}
    </section>
  )
}

export function Meter({ percent }: { percent: number }) {
  const level = percent >= 90 ? 'critical' : percent >= 80 ? 'serious' : ''
  return <div className={`meter ${level}`} role="img" aria-label={`${percent.toFixed(0)} percent`}><span style={{ width: `${Math.min(100, percent)}%` }} /></div>
}

export function Events({ events, showDevice }: { events: DeviceEvent[]; showDevice?: boolean }) {
  if (events.length === 0) return <p className="dim">Nothing has happened yet.</p>
  return (
    <ul className="events">
      {events.map(e => (
        <li key={e.id}>
          <Status kind={e.severity}><span className="sr-label">{e.severity}</span></Status>
          <span>{showDevice && <><Link to={`/devices/${e.device_id}`}>{e.device_name}</Link>: </>}{e.message}</span>
          <time dateTime={e.at} title={new Date(e.at).toLocaleString()}>{ago(e.at)}</time>
        </li>
      ))}
    </ul>
  )
}

export function Confirm({ open, title, body, confirm, onConfirm, onCancel, busy }: { open: boolean; title: string; body: string; confirm: string; onConfirm: () => void; onCancel: () => void; busy?: boolean }) {
  const ref = useRef<HTMLDialogElement>(null)
  useEffect(() => {
    if (open) ref.current?.showModal()
    else ref.current?.close()
  }, [open])
  return (
    <dialog ref={ref} onCancel={onCancel}>
      <h2>{title}</h2>
      <p>{body}</p>
      <div className="form-actions">
        <button className="btn danger" disabled={busy} onClick={onConfirm}>{confirm}</button>
        <button className="btn" onClick={onCancel}>Cancel</button>
      </div>
    </dialog>
  )
}

let pageTitle = ''
const titleWatchers = new Set<() => void>()

export function usePageTitle(title: string) {
  useEffect(() => {
    document.title = `${title} - ${brandName()}`
    pageTitle = title
    titleWatchers.forEach(notify => notify())
  }, [title])
}

// The current page's name, for the breadcrumbs to use instead of a record's ID.
export function useCurrentTitle() {
  return useSyncExternalStore(notify => {
    titleWatchers.add(notify)
    return () => { titleWatchers.delete(notify) }
  }, () => pageTitle)
}
