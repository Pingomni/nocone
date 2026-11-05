import { useQuery } from '@tanstack/react-query'
import { ChevronLeft, ChevronRight } from 'lucide-react'
import { useEffect, useMemo, useState, type ReactNode } from 'react'
import { Link } from 'react-router-dom'
import { Status } from './ui'
import { api } from '../lib/api'
import { ago, count } from '../lib/format'
import type { Alert } from '../lib/types'

export type LogKind = 'events' | 'syslog' | 'alerts'

const PAGE_SIZES = [25, 50, 100, 250, 500]
// The server stops counting here, because counting a huge log takes longer than searching it.
const COUNT_LIMIT = 100_000
const DATE_PRESETS = [
  { key: '', label: 'Any time' },
  { key: '1h', label: 'Last hour', hours: 1 },
  { key: '24h', label: 'Last 24 hours', hours: 24 },
  { key: '7d', label: 'Last 7 days', hours: 168 },
  { key: '30d', label: 'Last 30 days', hours: 720 },
  { key: 'custom', label: 'Choose dates' },
]
const SYSLOG_SEVERITY = ['Emergency', 'Alert', 'Critical', 'Error', 'Warning', 'Notice', 'Info', 'Debug']
const EVENT_SEVERITY = { good: 'Recovered', warning: 'Warning', serious: 'Serious', critical: 'Critical' }
const EVENT_TYPES = { availability: 'Availability', port: 'Ports', network: 'Addresses', config: 'Configuration', hardware: 'Hardware', system: 'System', security: 'Security', health: 'Health' }

interface LoggedEvent {
  id: number
  device_id: string
  device_name: string
  severity: keyof typeof EVENT_SEVERITY
  message: string
  at: string
  category: keyof typeof EVENT_TYPES
}

interface LoggedSyslog {
  id: number
  device_id: string
  device_name: string
  severity: number
  facility: number
  app: string
  message: string
  at: string
}

const syslogKind = (s: number) => (s <= 2 ? 'critical' : s === 3 ? 'serious' : s === 4 ? 'warning' : 'off')

function When({ at }: { at: string }) {
  return <td className="nw" title={ago(at)}>{new Date(at).toLocaleString()}</td>
}

function duration(from: string, to: string | null) {
  const seconds = Math.max(0, ((to ? new Date(to).getTime() : Date.now()) - new Date(from).getTime()) / 1000)
  if (seconds < 90) return `${Math.round(seconds)} s`
  if (seconds < 5400) return `${Math.round(seconds / 60)} min`
  if (seconds < 172800) return `${(seconds / 3600).toFixed(1)} h`
  return `${(seconds / 86400).toFixed(1)} days`
}

function pageNumbers(current: number, last: number): (number | '…')[] {
  const wanted = new Set([1, last, current - 1, current, current + 1, current - 2, current + 2])
  const list = [...wanted].filter(p => p >= 1 && p <= last).sort((a, b) => a - b)
  const out: (number | '…')[] = []
  list.forEach((p, i) => {
    if (i > 0 && p - list[i - 1] > 1) out.push('…')
    out.push(p)
  })
  return out
}

function localToIso(value: string) {
  return value ? new Date(value).toISOString() : ''
}

// One log with its filters and pages. It's the same on the Logs page and on a device, where the
// device column would only repeat itself.
export function LogViewer({ kind, deviceId, emptyHelp }: { kind: LogKind; deviceId?: string; emptyHelp?: ReactNode }) {
  const [text, setText] = useState('')
  const [query, setQuery] = useState('')
  const [severity, setSeverity] = useState('')
  const [type, setType] = useState('')
  const [preset, setPreset] = useState('')
  const [from, setFrom] = useState('')
  const [to, setTo] = useState('')
  const [limit, setLimit] = useState(50)
  const [page, setPage] = useState(1)
  // Waits for a pause in typing, rather than searching on every key.
  useEffect(() => {
    const timer = window.setTimeout(() => { setQuery(text.trim()); setPage(1) }, 300)
    return () => window.clearTimeout(timer)
  }, [text])
  // A new log starts with no filters from the last one.
  useEffect(() => { setSeverity(''); setType(''); setPage(1) }, [kind])

  const path = useMemo(() => {
    const params = new URLSearchParams({ limit: String(limit), offset: String((page - 1) * limit) })
    if (deviceId) params.set('device', deviceId)
    if (query) params.set('q', query)
    if (severity) params.set('severity', severity)
    if (type) params.set(kind === 'events' ? 'category' : 'state', type)
    const chosen = DATE_PRESETS.find(p => p.key === preset)
    if (chosen?.hours) {
      // Rounded to the minute, so that the query stays the same between refreshes.
      const start = Math.floor(Date.now() / 60_000) * 60_000 - chosen.hours * 3_600_000
      params.set('from', new Date(start).toISOString())
    }
    if (preset === 'custom') {
      if (from) params.set('from', localToIso(from))
      if (to) params.set('to', localToIso(to))
    }
    return `/logs/${kind}?${params}`
  }, [kind, deviceId, query, severity, type, preset, from, to, limit, page])

  const result = useQuery({
    queryKey: ['log', path],
    queryFn: () => api.get<{ total: number; items: unknown[] }>(path),
    refetchInterval: page === 1 ? 30_000 : false,
    placeholderData: previous => previous,
  })
  const total = result.data?.total ?? 0
  const items = result.data?.items ?? []
  const last = Math.max(1, Math.ceil(total / limit))
  const change = <T,>(setter: (value: T) => void) => (value: T) => { setter(value); setPage(1) }
  const filtered = !!(query || severity || type || preset)

  return (
    <>
      <div className="log-filters">
        <input className="input compact log-search" type="search" aria-label="Search messages" placeholder="Search messages" value={text} onChange={e => setText(e.target.value)} />
        <select className="input compact" aria-label="Severity" value={severity} onChange={e => change(setSeverity)(e.target.value)}>
          <option value="">Any severity</option>
          {kind === 'syslog' && SYSLOG_SEVERITY.slice(0, 7).map((name, i) => <option key={name} value={i}>{name} and worse</option>)}
          {kind === 'events' && Object.entries(EVENT_SEVERITY).map(([key, label]) => <option key={key} value={key}>{label}</option>)}
          {kind === 'alerts' && ['critical', 'serious', 'warning'].map(key => <option key={key} value={key}>{key.charAt(0).toUpperCase() + key.slice(1)}</option>)}
        </select>
        {kind === 'events' && (
          <select className="input compact" aria-label="Type" value={type} onChange={e => change(setType)(e.target.value)}>
            <option value="">Any type</option>
            {Object.entries(EVENT_TYPES).map(([key, label]) => <option key={key} value={key}>{label}</option>)}
          </select>
        )}
        {kind === 'alerts' && (
          <select className="input compact" aria-label="State" value={type} onChange={e => change(setType)(e.target.value)}>
            <option value="">Any state</option>
            <option value="firing">Active</option>
            <option value="resolved">Resolved</option>
          </select>
        )}
        <select className="input compact" aria-label="Date range" value={preset} onChange={e => change(setPreset)(e.target.value)}>
          {DATE_PRESETS.map(p => <option key={p.key} value={p.key}>{p.label}</option>)}
        </select>
        {preset === 'custom' && <label className="log-date">From<input className="input compact" type="datetime-local" value={from} onChange={e => change(setFrom)(e.target.value)} /></label>}
        {preset === 'custom' && <label className="log-date">To<input className="input compact" type="datetime-local" value={to} onChange={e => change(setTo)(e.target.value)} /></label>}
      </div>
      <section className="panel">
        {result.isError && <div className="notice" role="alert">{result.error.message}</div>}
        {result.isPending && <p role="status" className="loading">Loading…</p>}
        {result.isSuccess && total === 0 && <div className="dim log-empty">{filtered ? 'Nothing matches those filters.' : emptyHelp ?? 'Nothing here yet.'}</div>}
        {items.length > 0 && (
          <div className="tbl">
            <table className="log-table">
              {kind === 'events' && (
                <>
                  <thead><tr><th>Date</th>{!deviceId && <th>Device</th>}<th>Severity</th><th>Type</th><th>Message</th></tr></thead>
                  <tbody>{(items as LoggedEvent[]).map(e => (
                    <tr key={e.id}>
                      <When at={e.at} />
                      {!deviceId && <td className="nw"><Link to={`/devices/${e.device_id}`}>{e.device_name}</Link></td>}
                      <td className="nw"><Status kind={e.severity}>{EVENT_SEVERITY[e.severity] ?? e.severity}</Status></td>
                      <td className="dim nw">{EVENT_TYPES[e.category] ?? e.category}</td>
                      <td className="log-message">{e.message}</td>
                    </tr>
                  ))}</tbody>
                </>
              )}
              {kind === 'syslog' && (
                <>
                  <thead><tr><th>Date</th>{!deviceId && <th>Device</th>}<th>Severity</th><th>App</th><th>Message</th></tr></thead>
                  <tbody>{(items as LoggedSyslog[]).map(l => (
                    <tr key={`${l.id}-${l.at}`}>
                      <When at={l.at} />
                      {!deviceId && <td className="nw"><Link to={`/devices/${l.device_id}`}>{l.device_name}</Link></td>}
                      <td className="nw"><Status kind={syslogKind(l.severity)}>{SYSLOG_SEVERITY[l.severity]}</Status></td>
                      <td className="dim nw">{l.app || '–'}</td>
                      <td className="log-message mono-soft">{l.message}</td>
                    </tr>
                  ))}</tbody>
                </>
              )}
              {kind === 'alerts' && (
                <>
                  <thead><tr><th>Date</th>{!deviceId && <th>Device</th>}<th>Severity</th><th>Message</th><th>Status</th><th className="num">Lasted</th></tr></thead>
                  <tbody>{(items as Alert[]).map(a => {
                    const start = a.fired_at ?? a.started_at
                    return (
                      <tr key={a.id}>
                        <When at={start} />
                        {!deviceId && <td className="nw">{a.device_id ? <Link to={`/devices/${a.device_id}`}>{a.device_name}</Link> : a.device_name}</td>}
                        <td className="nw"><Status kind={a.severity}>{a.severity.charAt(0).toUpperCase() + a.severity.slice(1)}</Status></td>
                        <td className="log-message"><strong>{a.rule_name}</strong> {a.message}</td>
                        <td className="nw">{a.state === 'resolved' ? <Status kind="good">Resolved</Status> : a.acked_at ? <Status kind="off">Acknowledged</Status> : <Status kind="critical">Active</Status>}</td>
                        <td className="num nw">{duration(start, a.resolved_at)}</td>
                      </tr>
                    )
                  })}</tbody>
                </>
              )}
            </table>
          </div>
        )}
        {total > 0 && (
          <div className="log-pages">
            <span className="dim" role="status">{total >= COUNT_LIMIT ? `Over ${count(COUNT_LIMIT)}` : count(total)} {total === 1 ? 'item' : 'items'}</span>
            <nav className="pager" aria-label="Pages">
              <button type="button" aria-label="Previous page" disabled={page <= 1} onClick={() => setPage(page - 1)}><ChevronLeft size={15} aria-hidden="true" /></button>
              {pageNumbers(page, last).map((n, i) => n === '…'
                ? <span key={`gap-${i}`} className="dim">…</span>
                : <button type="button" key={n} aria-current={n === page ? 'page' : undefined} onClick={() => setPage(n)}>{count(n)}</button>)}
              <button type="button" aria-label="Next page" disabled={page >= last} onClick={() => setPage(page + 1)}><ChevronRight size={15} aria-hidden="true" /></button>
            </nav>
            <select className="input compact" aria-label="Items on each page" value={limit} onChange={e => change(setLimit)(Number(e.target.value))}>
              {PAGE_SIZES.map(size => <option key={size} value={size}>{size} on a page</option>)}
            </select>
          </div>
        )}
      </section>
    </>
  )
}
