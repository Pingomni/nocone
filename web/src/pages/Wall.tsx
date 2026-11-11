import { useQuery } from '@tanstack/react-query'
import { Expand, Minimize, X } from 'lucide-react'
import { useEffect, useRef, useState } from 'react'
import { Link } from 'react-router-dom'
import { BrandMark } from '../components/Brand'
import { groupAlerts } from '../components/Attention'
import { api } from '../lib/api'
import { bits, count } from '../lib/format'
import { deviceName, type Alert, type Overview, type Problem } from '../lib/types'
import { brandName } from '../lib/brand'

const EVERY = 15_000
// As many as fit at 720p with room to spare; the rest are counted.
const SHOWN = 6
const RANK = { critical: 0, serious: 1, warning: 2 } as const
const WORD = { critical: 'Critical', serious: 'Serious', warning: 'Warning' } as const

// "3 h 20 min", short enough to read across a room.
function lasting(since: string | null | undefined, now: number) {
  if (!since) return ''
  const minutes = Math.max(0, Math.round((now - new Date(since).getTime()) / 60000))
  if (minutes < 60) return `${minutes} min`
  if (minutes < 2880) return `${Math.floor(minutes / 60)} h ${minutes % 60 ? `${minutes % 60} min` : ''}`.trim()
  return `${Math.floor(minutes / 1440)} days`
}

function useClock() {
  const [now, setNow] = useState(() => Date.now())
  useEffect(() => {
    const timer = window.setInterval(() => setNow(Date.now()), 1000)
    return () => window.clearInterval(timer)
  }, [])
  return now
}

interface Item { key: string; severity: keyof typeof RANK; title: string; where: string; since: string | null; acked: boolean }

// Problems first, then alert groups, each worst first, with what's been acknowledged after the rest.
function attention(problems: Problem[], alerts: Alert[]): Item[] {
  const items: Item[] = [
    ...problems.map(p => ({ key: `p${p.id}`, severity: p.severity, title: p.title, where: p.device_name, since: p.opened_at ?? p.last_seen, acked: !!p.acked_at })),
    ...groupAlerts(alerts).map(g => ({
      key: `a${g.key}`,
      severity: g.severity,
      title: g.alerts.length > 1 ? `${count(g.alerts.length)} alerts: ${g.rule}` : g.alerts[0].message,
      where: g.device,
      since: g.since,
      acked: g.alerts.every(a => !!a.acked_at),
    })),
  ]
  return items.sort((a, b) => Number(a.acked) - Number(b.acked) || RANK[a.severity] - RANK[b.severity] || (a.since ?? '').localeCompare(b.since ?? ''))
}

// A screen for the wall of a network operations room: large, high contrast, nothing to click, and
// it keeps itself up to date.
export function Wall() {
  const screen = useRef<HTMLDivElement>(null)
  const [full, setFull] = useState(false)
  const now = useClock()
  const overview = useQuery({ queryKey: ['overview'], queryFn: () => api.get<Overview>('/overview'), refetchInterval: EVERY })
  const alerts = useQuery({ queryKey: ['alerts'], queryFn: () => api.get<Alert[]>('/alerts'), refetchInterval: EVERY })
  const problems = useQuery({ queryKey: ['problems', 'overview'], queryFn: () => api.get<Problem[]>('/problems'), refetchInterval: EVERY })
  useEffect(() => {
    document.title = `Wall screen - ${brandName()}`
    const onChange = () => setFull(!!document.fullscreenElement)
    document.addEventListener('fullscreenchange', onChange)
    return () => document.removeEventListener('fullscreenchange', onChange)
  }, [])
  // Keep the screen awake where the browser allows it.
  useEffect(() => {
    let lock: { release: () => Promise<void> } | null = null
    const wake = (navigator as Navigator & { wakeLock?: { request: (type: 'screen') => Promise<{ release: () => Promise<void> }> } }).wakeLock
    wake?.request('screen').then(l => { lock = l }).catch(() => {})
    return () => { lock?.release().catch(() => {}) }
  }, [])

  const o = overview.data
  const firing = alerts.data ?? []
  const items = attention(problems.data ?? [], firing)
  const open = items.filter(i => !i.acked)
  const critical = firing.filter(a => a.severity === 'critical').length
  const serious = firing.filter(a => a.severity === 'serious').length
  const state = !o ? 'loading' : open.some(i => i.severity === 'critical') || o.devices_unreachable > 0 ? 'critical' : open.length ? 'serious' : 'good'
  const stale = overview.isError || (overview.dataUpdatedAt > 0 && now - overview.dataUpdatedAt > EVERY * 4)
  const clock = new Date(now)
  return (
    <div className={`wall ${state}${full ? ' full' : ''}`} ref={screen}>
      <header className="wall-top">
        <span className="wall-brand"><BrandMark /></span>
        <span className="wall-state" role="status">{state === 'good' ? 'All clear' : state === 'loading' ? 'Loading…' : `${count(open.length)} ${open.length === 1 ? 'thing needs' : 'things need'} attention`}</span>
        {stale && <span className="wall-stale">Not updating: {overview.isError ? overview.error.message : `no answer from ${brandName()}`}</span>}
        <span className="wall-clock">
          <strong>{clock.toLocaleTimeString(undefined, { hour: '2-digit', minute: '2-digit' })}</strong>
          <small>{clock.toLocaleDateString(undefined, { weekday: 'long', day: 'numeric', month: 'long' })}</small>
        </span>
        <span className="wall-tools">
          <button type="button" className="wall-btn" aria-label={full ? 'Leave full screen' : 'Full screen'} onClick={() => (full ? document.exitFullscreen() : screen.current?.requestFullscreen?.())}>{full ? <Minimize size={20} /> : <Expand size={20} />}</button>
          {!full && <Link className="wall-btn" to="/dashboard" aria-label="Close the wall screen"><X size={20} /></Link>}
        </span>
      </header>

      {o && (
        <section className="wall-numbers">
          <div className={`wall-num${o.devices_down ? ' is-bad' : ''}`}>
            <span>Devices up</span>
            <strong>{count(o.devices_up)}<small> / {count(o.devices_total)}</small></strong>
            <em>{o.devices_down ? `${count(o.devices_down)} not answering` : 'All answering'}</em>
          </div>
          <div className={`wall-num${o.ports_down ? ' is-warn' : ''}`}>
            <span>Ports up</span>
            <strong>{o.ports_total ? `${((o.ports_up / o.ports_total) * 100).toFixed(1)}%` : '–'}</strong>
            <em>{count(o.ports_down)} down of {count(o.ports_total)}</em>
          </div>
          <div className={`wall-num${critical ? ' is-bad' : serious ? ' is-warn' : ''}`}>
            <span>Active alerts</span>
            <strong>{count(firing.length)}</strong>
            <em className="wall-sev"><i className="critical" />{count(critical)} <i className="serious" />{count(serious)} <i className="warning" />{count(firing.length - critical - serious)}</em>
          </div>
          <div className="wall-num">
            <span>Traffic now</span>
            <strong className="wall-traffic">{bits(o.in_bps)}<small> in</small></strong>
            <em>{bits(o.out_bps)} out{o.uplink.ports > 0 ? ` · uplink ${bits(o.uplink.in_bps)}` : ''}</em>
          </div>
        </section>
      )}

      <section className="wall-body">
        <div className="wall-panel wall-attention">
          <h2>Needs attention</h2>
          {items.length === 0 && <p className="wall-calm">Nothing needs attention.</p>}
          <ol>
            {items.slice(0, SHOWN).map(i => (
              <li key={i.key} className={`${i.severity}${i.acked ? ' acked' : ''}`}>
                <span className="wall-sevword">{WORD[i.severity]}</span>
                <span className="wall-what"><strong>{i.title}</strong>{i.where && <small>{i.where}</small>}</span>
                <span className="wall-for">{i.acked ? 'Acknowledged' : lasting(i.since, now)}</span>
              </li>
            ))}
          </ol>
          {items.length > SHOWN && <p className="wall-more">and {count(items.length - SHOWN)} more</p>}
        </div>
        <div className="wall-side">
          <div className="wall-panel">
            <h2>Devices down</h2>
            {!o?.down.length && <p className="wall-calm">None</p>}
            <ul className="wall-down">
              {o?.down.slice(0, 8).map(d => (
                <li key={d.id} className={d.status === 'down' ? 'critical' : 'warning'}>
                  <strong>{deviceName(d)}</strong>
                  <small>{d.status === 'down' ? 'Not reachable' : 'Not answering SNMP'}</small>
                </li>
              ))}
            </ul>
          </div>
          <div className="wall-panel">
            <h2>Recent changes</h2>
            <ul className="wall-events">
              {o?.events.slice(0, 6).map(e => (
                <li key={e.id} className={e.severity}><time>{new Date(e.at).toLocaleTimeString(undefined, { hour: '2-digit', minute: '2-digit' })}</time><span><b>{e.device_name}</b> {e.message}</span></li>
              ))}
            </ul>
          </div>
        </div>
      </section>
    </div>
  )
}
