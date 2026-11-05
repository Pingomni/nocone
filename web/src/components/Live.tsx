import { useQuery } from '@tanstack/react-query'
import { useEffect, useRef, useState, type CSSProperties } from 'react'
import { Link, useNavigate } from 'react-router-dom'
import { historyPath } from '../charts/history'
import { api } from '../lib/api'
import { bits, count } from '../lib/format'
import type { LiveDevice, RangeResult, RoleTraffic } from '../lib/types'

const calm = () => window.matchMedia('(prefers-reduced-motion: reduce)').matches

// A number that eases to each new value, so a change is seen rather than just appearing.
export function CountUp({ value, format }: { value: number; format: (n: number) => string }) {
  const [shown, setShown] = useState(0)
  const from = useRef(0)
  useEffect(() => {
    if (calm()) return
    const start = performance.now()
    const begin = from.current
    let frame = requestAnimationFrame(function step(now) {
      const progress = Math.min(1, (now - start) / 800)
      const current = begin + (value - begin) * (1 - (1 - progress) ** 3)
      from.current = current
      setShown(current)
      if (progress < 1) frame = requestAnimationFrame(step)
    })
    return () => cancelAnimationFrame(frame)
  }, [value])
  return <>{format(calm() ? value : shown)}</>
}

/** A part of a ring. With `to`, clicking that part opens the list it counts. */
export interface RingPart { value: number; color: string; label: string; to?: string }

// A donut of parts of a whole. It sweeps in on arrival and glides when the parts change.
export function Ring({ parts, pulse }: { parts: RingPart[]; pulse?: string }) {
  const navigate = useNavigate()
  const [ready, setReady] = useState(false)
  useEffect(() => {
    const frame = requestAnimationFrame(() => setReady(true))
    return () => cancelAnimationFrame(frame)
  }, [])
  const total = parts.reduce((sum, p) => sum + p.value, 0)
  const showing = parts.filter(p => p.value > 0).length
  const gap = showing > 1 ? 1.2 : 0 // Two pixels at this size, in a path measured as 100.
  const label = parts.map(p => `${count(p.value)} ${p.label}`).join(', ')
  const shares = parts.map(p => (total ? (p.value / total) * 100 : 0))
  return (
    <div className="ring" role="img" aria-label={label} title={label}>
      <svg viewBox="0 0 64 64">
        <circle className="ring-track" cx="32" cy="32" r="26" />
        {parts.map((p, i) => {
          const length = ready ? Math.max(0, shares[i] - gap) : 0
          const offset = ready ? -shares.slice(0, i).reduce((sum, share) => sum + share, 0) : 0
          const to = p.to && p.value > 0 ? p.to : undefined
          return (
            <circle key={p.label} className={`ring-part${to ? ' ring-link' : ''}`} cx="32" cy="32" r="26" pathLength={100} stroke={p.color} strokeDasharray={`${length} ${100 - length}`} strokeDashoffset={offset}
              {...(to ? { role: 'link', tabIndex: 0, 'aria-label': `${count(p.value)} ${p.label}, open the list`, onClick: () => navigate(to), onKeyDown: (e: React.KeyboardEvent) => { if (e.key === 'Enter') navigate(to) } } : {})}>
              <title>{`${count(p.value)} ${p.label}${to ? ', click to open the list' : ''}`}</title>
            </circle>
          )
        })}
      </svg>
      {pulse && <span className="live-dot" style={{ '--dot': pulse } as CSSProperties} />}
    </div>
  )
}

// The selected range's traffic, read at a glance. Both lines share one scale starting at zero.
export function TrafficSpark({ data }: { data?: RangeResult }) {
  const series = (data?.series ?? []).slice(0, 2).map(s => s.values)
  const max = Math.max(1, ...series.flat().map(v => v ?? 0))
  const y = (v: number) => 38 - (v / max) * 36
  const line = (values: (number | null)[]) => {
    const step = 100 / Math.max(1, values.length - 1)
    return values.map((v, i) => (v == null ? null : `${(i * step).toFixed(2)} ${y(v).toFixed(2)}`)).filter(Boolean).join(' L ')
  }
  const known = series.map(values => values.filter((v): v is number => v != null))
  if (series.length === 0 || known.some(values => values.length < 2)) return <div className="spark" />
  const colors = ['var(--series-1)', 'var(--series-2)']
  return (
    <div className="spark" aria-hidden="true">
      <svg viewBox="0 0 100 40" preserveAspectRatio="none">
        <path className="spark-area" d={`M 0 38 L ${line(series[0])} L 100 38 Z`} />
        {series.map((values, i) => <path key={i} className="spark-line" stroke={colors[i]} d={`M ${line(values)}`} />)}
      </svg>
      {known.map((values, i) => <span key={i} className="live-dot" style={{ '--dot': colors[i], top: `${(y(values[values.length - 1]) / 40) * 100}%` } as CSSProperties} />)}
    </div>
  )
}

// Time for one dot to move one space. A log scale, because links run from kilobits to many gigabits.
function flowSpeed(bps: number) {
  const scale = Math.min(1, Math.max(0, (Math.log10(Math.max(bps, 1)) - 3) / 8))
  return `${(2.4 - scale * 2.1).toFixed(2)}s`
}

function Flow({ bps, way }: { bps: number; way: 'in' | 'out' }) {
  return <div className={`flow flow-${way}`}>{bps > 0 && <i style={{ '--flow': flowSpeed(bps) } as CSSProperties} />}</div>
}

export function LiveDevices({ devices }: { devices: LiveDevice[] }) {
  return (
    <div className="live-rows">
      {devices.map(d => (
        <Link className="live-row" to={`/devices/${d.id}`} key={d.id}>
          <span className="live-name">
            <span className="live-dot" style={{ '--dot': d.status === 'up' ? 'var(--good)' : d.status === 'down' ? 'var(--critical)' : 'var(--warning)' } as CSSProperties} />
            <span className="live-title"><strong>{d.name}</strong><small className="mono">{d.host}</small></span>
          </span>
          {d.status === 'up' ? (
            <>
              <span className="flows"><Flow bps={d.in_bps} way="in" /><Flow bps={d.out_bps} way="out" /></span>
              <span className="flow-values"><span>{bits(d.in_bps)}</span><span>{bits(d.out_bps)}</span></span>
            </>
          ) : <span className="live-stopped">{d.status === 'down' ? 'Down' : d.status === 'snmp_down' ? 'SNMP not answering' : 'Waiting for first poll'}</span>}
          <span className="live-stat"><small>Ports up</small>{count(d.ports_up)} / {count(d.ports_total)}</span>
          <span className="live-stat"><small>CPU</small>{d.cpu_percent == null ? '–' : `${Math.round(d.cpu_percent)}%`}</span>
        </Link>
      ))}
    </div>
  )
}

// How long since fresh data, and a thin bar filling up to the next refresh.
export function RefreshBar({ at, every }: { at: number; every: number }) {
  return <div className="refresh-bar" aria-hidden="true"><span key={at} style={{ animationDuration: `${every}ms` }} /></div>
}

const ROLES = {
  uplink: { title: 'Uplink traffic', prefix: 'UPLINK:' },
  exchange: { title: 'Exchange traffic', prefix: 'EX:' },
} as const

export type PortRole = keyof typeof ROLES

// Traffic through the ports whose description marks them as uplinks or exchange links.
export function RoleTile({ role, total, range, className = 's6' }: { role: PortRole; total: RoleTraffic; range: string; className?: string }) {
  const { title, prefix } = ROLES[role]
  const history = useQuery({
    queryKey: ['role-traffic', role, range],
    queryFn: () => api.get<RangeResult>(`/overview/role-traffic?role=${role}&range=${range}`),
    refetchInterval: 30_000,
    enabled: total.ports > 0,
    placeholderData: previous => previous,
  })
  if (total.ports === 0) {
    return (
      <section className={`card tile role-tile ${className}`}>
        <div className="tile-text">
          <div className="label">{title}</div>
          <div className="role-empty">No ports yet. Start a port's description with <code>{prefix}</code> on the device to count it here.</div>
        </div>
      </section>
    )
  }
  return (
    <section className={`card tile with-visual role-tile ${className}`}>
      <div className="tile-text">
        <div className="label">{title}</div>
        <div className="value role-value"><span><CountUp value={total.in_bps} format={bits} /><small> in</small></span><span><CountUp value={total.out_bps} format={bits} /><small> out</small></span></div>
        <div className="delta"><Link to={`/connections?role=${role}`}>{count(total.ports)} {total.ports === 1 ? 'port' : 'ports'}</Link>{total.down > 0 && <span className="role-down">, {count(total.down)} down</span>}</div>
      </div>
      <Link className="tile-visual" to={historyPath(title, { src: `/overview/role-traffic?role=${role}`, mirror: true })} title="Open with its whole history" aria-label={`${title} history`}><TrafficSpark data={history.data} /></Link>
    </section>
  )
}
