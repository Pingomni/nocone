import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { ArrowLeft, Check, Network, X } from 'lucide-react'
import { Link, useParams } from 'react-router-dom'
import { UPlotChart } from '../charts/UPlotChart'
import { Affects } from '../components/Affects'
import { Status, usePageTitle } from '../components/ui'
import { api } from '../lib/api'
import { refreshIncidents } from '../lib/incidents'
import { ago, bits, count, duration } from '../lib/format'
import type { Alert, DeviceEvent, Problem, RangeResult } from '../lib/types'
import { AlertTable } from './Alerts'

interface Occurrence { id: string; opened_at: string | null; resolved_at: string | null; closed_by: string }
interface ProblemDetailData extends Problem { earlier: Occurrence[] }

const LABEL = { warning: 'Warning', serious: 'Serious', critical: 'Critical' } as const
const when = (at: string) => new Date(at).toLocaleString(undefined, { dateStyle: 'medium', timeStyle: 'short' })
const lasted = (from: string, to: string) => duration(Math.max(60, (new Date(to).getTime() - new Date(from).getTime()) / 1000))

// The shortest period of graph that still shows the device from before the problem was found.
function rangeFor(openedAt: string | null): { range: string; words: string } {
  const hours = openedAt ? (Date.now() - new Date(openedAt).getTime()) / 3_600_000 : 0
  if (hours < 4) return { range: '6h', words: 'the last 6 hours' }
  if (hours < 20) return { range: '24h', words: 'the last day' }
  if (hours < 150) return { range: '7d', words: 'the last week' }
  return { range: '30d', words: 'the last month' }
}

function DeviceGraph({ deviceId, kind, title, range, fmt, yMax, area }: { deviceId: string; kind: string; title: string; range: string; fmt: (v: number) => string; yMax?: number; area?: boolean }) {
  const src = `/devices/${deviceId}/metrics?kind=${kind}`
  const graph = useQuery({ queryKey: ['problem-graph', deviceId, kind, range], queryFn: () => api.get<RangeResult>(`${src}&range=${range}`), refetchInterval: 120_000 })
  return (
    <div className="problem-graph">
      <h3>{title}</h3>
      <div className="chart small"><UPlotChart data={graph.data} colors={['--series-1', '--series-2']} fmt={fmt} yMax={yMax} area={area} label={title} compact history={{ src, yMax, area }} emptyText="Nothing was recorded for this device over this period." /></div>
    </div>
  )
}

// What happened to the problem, in order.
function Timeline({ p }: { p: ProblemDetailData }) {
  const steps: { at: string | null; text: string; kind: 'bad' | 'good' | 'neutral' | 'waiting' }[] = []
  if (p.opened_at) steps.push({ at: p.opened_at, text: 'Found', kind: 'bad' })
  if (p.acked_at) steps.push({ at: p.acked_at, text: `Acknowledged by ${p.acked_by}`, kind: 'neutral' })
  if (p.state === 'open') {
    steps.push({ at: p.last_seen, text: 'Last seen still happening', kind: 'bad' })
    steps.push({ at: null, text: 'Not cleared yet. It moves to resolved once it has stayed clear for 15 minutes.', kind: 'waiting' })
  } else if (p.closed_at) {
    steps.push({ at: p.closed_at, text: `Closed by ${p.closed_by}`, kind: 'good' })
  } else if (p.resolved_at) {
    steps.push({ at: p.last_seen, text: 'Last seen happening', kind: 'bad' })
    steps.push({ at: p.resolved_at, text: 'Cleared by itself', kind: 'good' })
  }
  return (
    <ol className="problem-timeline">
      {steps.map((s, i) => (
        <li key={i} className={s.kind}>
          <span className="problem-step">{s.text}</span>
          {s.at && <time dateTime={s.at} title={ago(s.at)}>{when(s.at)}</time>}
        </li>
      ))}
    </ol>
  )
}

export function ProblemDetail({ canAck }: { canAck: boolean }) {
  const { id = '' } = useParams()
  const queryClient = useQueryClient()
  const problem = useQuery({ queryKey: ['problems', 'one', id], queryFn: () => api.get<ProblemDetailData>(`/problems/${id}`), refetchInterval: 30_000 })
  const p = problem.data
  usePageTitle(p?.title ?? 'Problem')
  const deviceId = p?.device_id ?? ''
  const alerts = useQuery({ queryKey: ['alerts'], queryFn: () => api.get<Alert[]>('/alerts'), enabled: !!deviceId, refetchInterval: 30_000 })
  // What the device logged from an hour before it was found until it was last seen.
  const from = p?.opened_at ? new Date(new Date(p.opened_at).getTime() - 3_600_000).toISOString() : ''
  const to = p ? new Date(new Date(p.resolved_at ?? p.last_seen).getTime() + 900_000).toISOString() : ''
  const events = useQuery({
    queryKey: ['problem-events', deviceId, from, to],
    enabled: !!deviceId && !!from,
    queryFn: () => api.get<{ total: number; items: DeviceEvent[] }>(`/logs/events?device=${deviceId}&from=${encodeURIComponent(from)}&to=${encodeURIComponent(to)}&limit=40`),
  })
  const refresh = () => refreshIncidents(queryClient)
  const ack = useMutation({ mutationFn: () => api.post(`/problems/${id}/ack`), onSettled: refresh })
  const close = useMutation({ mutationFn: () => api.post(`/problems/${id}/close`), onSettled: refresh })

  if (problem.isPending) return <p role="status" className="loading">Loading…</p>
  if (problem.isError || !p) {
    return <div className="card empty"><h2>This problem can't be shown</h2><p>{problem.error?.message ?? 'It may have been removed with its device.'}</p><Link className="btn" to="/problems">All problems</Link></div>
  }
  const open = p.state === 'open'
  const onDevice = (alerts.data ?? []).filter(a => a.device_id === deviceId)
  const { range, words } = rangeFor(p.opened_at)
  const evidence = p.evidence.filter(Boolean)
  return (
    <div className="problem-page">
      <Link className="problem-back" to="/problems"><ArrowLeft size={14} aria-hidden="true" /> All problems</Link>
      <header className={`problem-top ${open ? p.severity : 'resolved'}`}>
        <div className="problem-top-main">
          {open ? <Status kind={p.severity}>{LABEL[p.severity]}</Status> : <Status kind="good">{p.closed_at ? 'Closed' : 'Resolved'}</Status>}
          <h1>{p.title}</h1>
          <p className="problem-meta">
            {p.device_id ? <Link to={`/devices/${p.device_id}`}>{p.device_name}</Link> : <span className="problem-scope"><Network size={13} aria-hidden="true" /> Whole network</span>}
            {p.opened_at && <span>Found {ago(p.opened_at)}</span>}
            {open && p.opened_at && <span>Going on for {lasted(p.opened_at, new Date().toISOString())}</span>}
            {!open && p.opened_at && p.resolved_at && <span>Lasted {lasted(p.opened_at, p.resolved_at)}</span>}
            {p.occurrences > 1 && <span>Has happened {count(p.occurrences)} times</span>}
            {p.acked_at && open && <span>Acknowledged by {p.acked_by}</span>}
          </p>
          {p.device_id && open && <p className="problem-meta"><Affects deviceId={p.device_id} /></p>}
        </div>
        {canAck && open && (
          <div className="problem-top-actions">
            {!p.acked_at && <button type="button" className="btn primary" disabled={ack.isPending} onClick={() => ack.mutate()}><Check size={14} aria-hidden="true" /> Acknowledge</button>}
            <button type="button" className="btn" disabled={close.isPending} title="Takes it off the list. If it is still happening, it opens again at the next check, within a minute." onClick={() => close.mutate()}><X size={14} aria-hidden="true" /> Close</button>
          </div>
        )}
      </header>
      {(ack.isError || close.isError) && <div className="notice" role="alert">{(ack.error ?? close.error)?.message}</div>}

      <div className="problem-columns">
        <div className="problem-main">
          <section className="panel">
            <h2 className="panel-title">What was found</h2>
            <p className="problem-cause">{p.cause || 'No further description was recorded.'}</p>
            {p.advice && <><h3 className="problem-sub">What to check</h3><p>{p.advice}</p></>}
            {evidence.length > 0 && <><h3 className="problem-sub">Evidence</h3><ul className="problem-evidence">{evidence.map(line => <li key={line}>{line}</li>)}</ul></>}
          </section>

          {p.device_id && (
            <section className="panel">
              <h2 className="panel-title">Alerts on {p.device_name} now <Link className="btn small" to={`/devices/${p.device_id}?tab=alerts`}>Its alert log</Link></h2>
              {alerts.isPending ? <p role="status" className="dim">Loading…</p> : onDevice.length === 0
                ? <p className="dim">No alert is active on this device.</p>
                : <AlertTable alerts={onDevice} canAck={canAck} hideDevice />}
            </section>
          )}

          {p.device_id && (
            <section className="panel">
              <h2 className="panel-title">What the device logged around then <Link className="btn small" to={`/devices/${p.device_id}?tab=logs`}>All its logs</Link></h2>
              {events.isPending ? <p role="status" className="dim">Loading…</p> : (events.data?.items.length ?? 0) === 0
                ? <p className="dim">Nothing was logged for this device between an hour before the problem was found and when it was last seen.</p>
                : (
                  <ul className="problem-events">
                    {events.data?.items.map(e => (
                      <li key={e.id}>
                        <time dateTime={e.at}>{when(e.at)}</time>
                        <Status kind={e.severity === 'good' ? 'good' : e.severity}>{e.severity === 'good' ? 'Recovered' : LABEL[e.severity]}</Status>
                        <span>{e.message}</span>
                      </li>
                    ))}
                  </ul>
                )}
              {(events.data?.total ?? 0) > (events.data?.items.length ?? 0) && <p className="dim">Showing the latest {events.data?.items.length} of {count(events.data?.total ?? 0)}.</p>}
            </section>
          )}

          {p.device_id && (
            <section className="panel">
              <h2 className="panel-title">The device over {words}</h2>
              <div className="problem-graphs">
                <DeviceGraph deviceId={p.device_id} kind="availability" title="Availability" range={range} fmt={v => `${v.toFixed(v >= 99.95 || v === 0 ? 0 : 1)}%`} yMax={100} area />
                <DeviceGraph deviceId={p.device_id} kind="traffic" title="Traffic" range={range} fmt={bits} area />
              </div>
            </section>
          )}
        </div>

        <aside className="problem-side">
          <section className="panel">
            <h2 className="panel-title">What happened</h2>
            <Timeline p={p} />
          </section>
          <section className="panel">
            <h2 className="panel-title">Earlier times</h2>
            {p.earlier.length === 0 ? <p className="dim">{p.occurrences > 1 ? `It was closed and came back ${p.occurrences - 1 === 1 ? 'once' : `${count(p.occurrences - 1)} times`} since it was first found. The device's log shows when.` : 'This is the first time it has been found.'}</p> : (
              <ul className="problem-earlier">
                {p.earlier.map(o => (
                  <li key={o.id}>
                    <Link to={`/problems/${o.id}`}>{o.opened_at ? when(o.opened_at) : 'Earlier'}</Link>
                    <span className="dim">{o.opened_at && o.resolved_at ? `lasted ${lasted(o.opened_at, o.resolved_at)}` : ''}{o.closed_by ? `, closed by ${o.closed_by}` : ', cleared by itself'}</span>
                  </li>
                ))}
              </ul>
            )}
          </section>
        </aside>
      </div>
    </div>
  )
}
