import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Check, Network, Search, X } from 'lucide-react'
import { useState } from 'react'
import { Link, useSearchParams } from 'react-router-dom'
import { Status, usePageTitle } from '../components/ui'
import { Affects } from '../components/Affects'
import { api } from '../lib/api'
import { ago, count } from '../lib/format'
import { deviceName, type Device, type Problem, type ProblemScan } from '../lib/types'
import { brandName } from '../lib/brand'

const LABEL = { warning: 'Warning', serious: 'Serious', critical: 'Critical' } as const

export function ProblemList({ problems, canAck, hideDevice, brief }: { problems: Problem[]; canAck: boolean; hideDevice?: boolean; brief?: boolean }) {
  const queryClient = useQueryClient()
  const ack = useMutation({
    mutationFn: (id: string) => api.post(`/problems/${id}/ack`),
    onSettled: () => queryClient.invalidateQueries({ queryKey: ['problems'] }),
  })
  const close = useMutation({
    mutationFn: (id: string) => api.post(`/problems/${id}/close`),
    onSettled: () => queryClient.invalidateQueries({ queryKey: ['problems'] }),
  })
  return (
    <ul className="problems">
      {problems.map(p => (
        <li key={p.id} className={`problem ${p.state === 'resolved' ? 'resolved' : p.severity}`}>
          <div className="problem-head">
            {p.state === 'resolved' ? <Status kind="good">{p.closed_at ? 'Closed' : 'Resolved'}</Status> : <Status kind={p.severity}>{LABEL[p.severity]}</Status>}
            <strong><Link className="problem-title" to={`/problems/${p.id}`}>{p.title}</Link></strong>
            {canAck && p.state === 'open' && !p.acked_at && (
              <button type="button" className="btn small" disabled={ack.isPending} onClick={() => ack.mutate(p.id)}><Check size={13} aria-hidden="true" /> Acknowledge</button>
            )}
            {canAck && p.state === 'open' && <button type="button" className="btn small" disabled={close.isPending} title="Takes it off the list. If it is still happening, it opens again at the next check, within a minute." onClick={() => close.mutate(p.id)}><X size={13} aria-hidden="true" /> Close</button>}
          </div>
          <p className="problem-meta">
            {!hideDevice && (p.device_id ? <Link to={`/devices/${p.device_id}`}>{p.device_name}</Link> : <span className="problem-scope"><Network size={13} aria-hidden="true" /> Whole network</span>)}
            {p.device_id && p.state !== 'resolved' && <Affects deviceId={p.device_id} />}
            {p.opened_at && <span>Found {ago(p.opened_at)}</span>}
            {p.resolved_at && <span>{p.closed_at ? `Closed by ${p.closed_by} ${ago(p.closed_at)}` : `Cleared ${ago(p.resolved_at)}`}</span>}
            {p.occurrences > 1 && <span>Has happened {count(p.occurrences)} times</span>}
            {p.acked_at && <span>Acknowledged by {p.acked_by}</span>}
          </p>
          {!brief && (
            <>
              <p>{p.cause}</p>
              {p.state !== 'resolved' && p.advice && <p><span className="dim">What to check:</span> {p.advice}</p>}
              {p.evidence.filter(Boolean).length > 0 && <ul className="problem-evidence">{p.evidence.filter(Boolean).map(line => <li key={line}>{line}</li>)}</ul>}
            </>
          )}
        </li>
      ))}
    </ul>
  )
}

function scanMessage(scan: ProblemScan) {
  const parts = [`Checked ${count(scan.devices)} ${scan.devices === 1 ? 'device' : 'devices'}.`]
  parts.push(scan.opened ? `${count(scan.opened)} new.` : 'Nothing new.')
  parts.push(`${count(scan.open)} open.`)
  if (scan.watching) parts.push(`${count(scan.watching)} being watched, and will open only if ${scan.watching === 1 ? 'it lasts' : 'they last'}.`)
  return parts.join(' ')
}

export function Problems({ canAck, canScan, unscoped }: { canAck: boolean; canScan: boolean; unscoped: boolean }) {
  usePageTitle('Problems')
  const [params, setParams] = useSearchParams()
  const device = params.get('device') ?? ''
  const [resolved, setResolved] = useState(false)
  const [from, setFrom] = useState('')
  const [to, setTo] = useState('')
  const dates = resolved ? [from && `from=${encodeURIComponent(new Date(from).toISOString())}`, to && `to=${encodeURIComponent(new Date(to).toISOString())}`].filter(Boolean).join('&') : ''
  const queryClient = useQueryClient()
  const devices = useQuery({ queryKey: ['devices'], queryFn: () => api.get<Device[]>('/devices') })
  const problems = useQuery({
    queryKey: ['problems', device, resolved, dates],
    queryFn: () => api.get<Problem[]>(`${device ? `/devices/${device}` : ''}/problems${resolved ? `?state=resolved${dates && `&${dates}`}` : ''}`),
    refetchInterval: 30_000,
  })
  const scan = useMutation({
    mutationFn: () => api.post<ProblemScan>(`${device ? `/devices/${device}` : ''}/problems/scan`),
    onSettled: () => queryClient.invalidateQueries({ queryKey: ['problems'] }),
  })
  const list = problems.data ?? []
  return (
    <>
      <div className="head">
        <h1>Problems<span className="sub">Worked out each minute from everything {brandName()} collects, for each device and across devices</span></h1>
        <div className="problem-actions">
          <label className="sr-label" htmlFor="problem-device">Devices to look at</label>
          <select id="problem-device" className="input" value={device} onChange={e => { scan.reset(); setParams(e.target.value ? { device: e.target.value } : {}) }}>
            {unscoped && <option value="">All devices</option>}
            {!unscoped && !device && <option value="">Choose a device</option>}
            {(devices.data ?? []).map(d => <option key={d.id} value={d.id}>{deviceName(d)}</option>)}
          </select>
          {canScan && (device || unscoped) && <button type="button" className="btn primary" disabled={scan.isPending} onClick={() => scan.mutate()}><Search size={15} aria-hidden="true" /> {scan.isPending ? 'Checking…' : 'Check now'}</button>}
        </div>
      </div>
      {scan.isError && <div className="notice" role="alert">{scan.error.message}</div>}
      {scan.data && <p className="problem-result" role="status">{scanMessage(scan.data)}</p>}
      <div className="problem-tabs" role="group" aria-label="Which problems">
        <button type="button" className="btn small" aria-pressed={!resolved} onClick={() => setResolved(false)}>Open</button>
        <button type="button" className="btn small" aria-pressed={resolved} onClick={() => setResolved(true)}>Resolved and closed</button>
        {resolved && <label className="log-date">From<input className="input compact" type="datetime-local" value={from} onChange={e => setFrom(e.target.value)} /></label>}
        {resolved && <label className="log-date">To<input className="input compact" type="datetime-local" value={to} onChange={e => setTo(e.target.value)} /></label>}
      </div>
      {problems.isError && <div className="notice" role="alert">{problems.error.message}</div>}
      {problems.isPending ? <p role="status" className="loading">Loading…</p> : list.length === 0 ? (
        <div className="card empty"><h2>{resolved ? 'No resolved problems yet' : 'No problems found'}</h2><p>{resolved ? 'Problems move here once they have stayed clear for 15 minutes, or when someone closes them.' : device ? 'Nothing looks wrong on this device right now.' : 'Nothing looks wrong on your devices right now.'}</p></div>
      ) : <ProblemList problems={list} canAck={canAck} hideDevice={Boolean(device)} />}
      {resolved && list.length >= 200 && <p className="dim">Showing the latest 200. Choose dates to see earlier ones.</p>}
    </>
  )
}
