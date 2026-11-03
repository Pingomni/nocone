import { AlertsRaisedBody } from '../components/AlertsRaised'
import { DowntimeChart } from '../components/DowntimeChart'
import { TopTalkers } from '../components/TopTalkers'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { useState, type FormEvent, type ReactNode } from 'react'
import ReactGridLayout, { useContainerWidth, verticalCompactor, type Layout } from 'react-grid-layout'
import 'react-grid-layout/css/styles.css'
import { Link } from 'react-router-dom'
import { RangeSelect, type Range } from '../charts/RangeSelect'
import { UPlotChart } from '../charts/UPlotChart'
import { Card, Confirm, Events, Meter, Status, usePageTitle } from '../components/ui'
import { api } from '../lib/api'
import { ago, bits, count } from '../lib/format'
import type { Alert, Channel, Device, DeviceGroup, FleetEntity, LogEntry, Overview, RangeResult, ReportSchedule, ServiceCheck, TrapEntry } from '../lib/types'
import { AlertTable } from './Alerts'

const FLEET_TABS = [
  { label: 'Problems', kind: '', state: 'critical' },
  { label: 'Sensors', kind: 'sensor', state: '' },
  { label: 'Processors', kind: 'processor', state: '' },
  { label: 'Memory', kind: 'memory', state: '' },
  { label: 'Storage', kind: 'storage', state: '' },
  { label: 'Inventory', kind: 'inventory', state: '' },
  { label: 'BGP', kind: 'bgp_peer', state: '' },
  { label: 'OSPF', kind: 'ospf_neighbour', state: '' },
  { label: 'VLANs', kind: 'vlan', state: '' },
]

export function Fleet() {
  usePageTitle('Health')
  const [tab, setTab] = useState(FLEET_TABS[0])
  const items = useQuery({
    queryKey: ['fleet', tab.kind, tab.state],
    queryFn: () => api.get<FleetEntity[]>(`/entities?kind=${tab.kind}&state=${tab.state}&limit=500`),
    refetchInterval: 30_000,
  })
  const attrKeys = [...new Set((items.data ?? []).flatMap(e => Object.keys(e.attrs ?? {})))].filter(k => k !== 'total').sort().slice(0, 5)
  return (
    <>
      <div className="head"><h1>Health<span className="sub">Across every device, with problems first.</span></h1></div>
      <section className="card">
        <div className="subtabs" role="group" aria-label="Health sections">
          {FLEET_TABS.map(t => <button key={t.label} aria-pressed={t.label === tab.label} onClick={() => setTab(t)}>{t.label}</button>)}
        </div>
        {items.isError && <div className="notice" role="alert">{items.error.message}</div>}
        {items.data?.length === 0 && <p className="dim">{tab.state ? 'No problems found.' : 'Nothing collected yet.'}</p>}
        {!!items.data?.length && (
          <div className="tbl">
            <table>
              <thead><tr><th>Device</th><th>Name</th><th>State</th><th className="num">Value</th><th />{attrKeys.map(k => <th key={k}>{k.replaceAll('_', ' ')}</th>)}</tr></thead>
              <tbody>
                {items.data.map(e => (
                  <tr key={e.id}>
                    <td className="nw"><Link to={`/devices/${e.device_id}`}>{e.device_name}</Link></td>
                    <td>{e.name}</td>
                    <td>{e.state === 'ok' ? <Status kind="good">{e.state_text || 'OK'}</Status> : e.state === 'warning' ? <Status kind="warning">{e.state_text}</Status> : e.state === 'critical' ? <Status kind="critical">{e.state_text}</Status> : <span className="dim">{e.state_text || '–'}</span>}</td>
                    <td className="num nw">{e.value == null ? '–' : `${e.value.toLocaleString('en-US', { maximumFractionDigits: 1 })}${e.unit === '%' ? '%' : e.unit ? ` ${e.unit}` : ''}`}</td>
                    <td style={{ width: 110 }}>{e.unit === '%' && e.value != null && <Meter percent={e.value} />}</td>
                    {attrKeys.map(k => <td key={k} className="dim">{e.attrs?.[k] || '–'}</td>)}
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        )}
      </section>
    </>
  )
}

const SEVERITY = ['Emergency', 'Alert', 'Critical', 'Error', 'Warning', 'Notice', 'Info', 'Debug']
const severityKind = (s: number) => (s <= 2 ? 'critical' : s === 3 ? 'serious' : s === 4 ? 'warning' : 'off')

export function Logs() {
  usePageTitle('Logs')
  const [view, setView] = useState<'syslog' | 'traps'>('syslog')
  const [query, setQuery] = useState('')
  const [severity, setSeverity] = useState('7')
  const logs = useQuery({
    queryKey: ['logs', query, severity],
    queryFn: () => api.get<LogEntry[]>(`/logs?q=${encodeURIComponent(query)}&severity=${severity}`),
    refetchInterval: 15_000,
    enabled: view === 'syslog',
    placeholderData: prev => prev,
  })
  const traps = useQuery({ queryKey: ['traps'], queryFn: () => api.get<TrapEntry[]>('/traps'), refetchInterval: 15_000, enabled: view === 'traps' })
  return (
    <>
      <div className="head">
        <h1>Logs<span className="sub">Syslog and SNMP traps sent by your devices. Only known device addresses are accepted.</span></h1>
        {view === 'syslog' && <input className="input compact" type="search" aria-label="Search messages" placeholder="Search messages" value={query} onChange={e => setQuery(e.target.value)} />}
        {view === 'syslog' && (
          <select className="btn" aria-label="Minimum severity" value={severity} onChange={e => setSeverity(e.target.value)}>
            <option value="7">All severities</option>
            {SEVERITY.slice(0, 7).map((s, i) => <option key={s} value={i}>{s} and worse</option>)}
          </select>
        )}
      </div>
      <section className="card">
        <div className="subtabs" role="group" aria-label="Log type">
          <button aria-pressed={view === 'syslog'} onClick={() => setView('syslog')}>Syslog</button>
          <button aria-pressed={view === 'traps'} onClick={() => setView('traps')}>SNMP traps</button>
        </div>
        {view === 'syslog' ? (
          <>
            {logs.isError && <div className="notice" role="alert">{logs.error.message}</div>}
            {logs.data?.length === 0 && <p className="dim">No messages. Point your devices' syslog at this server's listener to see them here.</p>}
            {!!logs.data?.length && (
              <div className="tbl"><table>
                <thead><tr><th>When</th><th>Device</th><th>Severity</th><th>App</th><th>Message</th></tr></thead>
                <tbody>{logs.data.map(l => (
                  <tr key={`${l.id}-${l.at}`}>
                    <td className="nw">{new Date(l.at).toLocaleString()}</td>
                    <td className="nw"><Link to={`/devices/${l.device_id}`}>{l.device_name}</Link></td>
                    <td><Status kind={severityKind(l.severity)}>{SEVERITY[l.severity]}</Status></td>
                    <td className="dim nw">{l.app || '–'}</td>
                    <td>{l.message}</td>
                  </tr>
                ))}</tbody>
              </table></div>
            )}
          </>
        ) : (
          <>
            {traps.isError && <div className="notice" role="alert">{traps.error.message}</div>}
            {traps.data?.length === 0 && <p className="dim">No traps received yet.</p>}
            {!!traps.data?.length && (
              <div className="tbl"><table>
                <thead><tr><th>When</th><th>Device</th><th>Trap</th><th>Values</th></tr></thead>
                <tbody>{traps.data.map(t => (
                  <tr key={t.id}>
                    <td className="nw">{new Date(t.at).toLocaleString()}</td>
                    <td className="nw"><Link to={`/devices/${t.device_id}`}>{t.device_name}</Link></td>
                    <td className={t.trap_name ? undefined : 'mono'} title={t.trap_oid}>{t.trap_name || t.trap_oid}</td>
                    <td className="dim mono">{Object.entries(t.vars).slice(0, 4).map(([k, v]) => `${k}=${v}`).join('  ')}</td>
                  </tr>
                ))}</tbody>
              </table></div>
            )}
          </>
        )}
      </section>
    </>
  )
}

const CHECK_KINDS = { http: 'Website (HTTP or HTTPS)', tcp: 'TCP port', tls: 'TLS certificate', dns: 'DNS name' } as const
const PLACEHOLDER = { http: 'https://example.com', tcp: 'example.com:443', tls: 'example.com:443', dns: 'example.com' }

export function Services({ canWrite }: { canWrite: boolean }) {
  usePageTitle('Service checks')
  const queryClient = useQueryClient()
  const checks = useQuery({ queryKey: ['checks'], queryFn: () => api.get<ServiceCheck[]>('/checks'), refetchInterval: 15_000 })
  const [name, setName] = useState('')
  const [kind, setKind] = useState<ServiceCheck['kind']>('http')
  const [target, setTarget] = useState('')
  const [interval, setIntervalValue] = useState('60')
  const [expect, setExpect] = useState('')
  const [error, setError] = useState('')
  const [deleting, setDeleting] = useState<ServiceCheck | null>(null)
  const refresh = () => queryClient.invalidateQueries({ queryKey: ['checks'] })
  const create = useMutation({
    mutationFn: () => api.post('/checks', { name, kind, target, interval_s: Number(interval), expect }),
    onSuccess: () => { setName(''); setTarget(''); setExpect(''); setError(''); refresh() },
    onError: e => setError(e.message),
  })
  const remove = useMutation({ mutationFn: (c: ServiceCheck) => api.delete(`/checks/${c.id}`), onSuccess: () => { setDeleting(null); refresh() }, onError: () => setDeleting(null) })
  function submit(event: FormEvent) {
    event.preventDefault()
    setError('')
    create.mutate()
  }
  return (
    <>
      <div className="head"><h1>Service checks<span className="sub">Tested from this server: websites, ports, DNS names and certificate expiry.</span></h1></div>
      <div className="grid">
        <section className="card s12">
          {checks.isError && <div className="notice" role="alert">{checks.error.message}</div>}
          {checks.data?.length === 0 && <p className="dim">No checks yet.</p>}
          {!!checks.data?.length && (
            <div className="tbl"><table>
              <thead><tr><th>Name</th><th>Type</th><th>Target</th><th>Status</th><th>Detail</th><th className="num">Response</th><th className="num">Certificate expires</th><th className="num">Last run</th>{canWrite && <th />}</tr></thead>
              <tbody>{checks.data.map(c => (
                <tr key={c.id}>
                  <td className="nw"><strong>{c.name}</strong></td>
                  <td className="dim nw">{c.kind.toUpperCase()}</td>
                  <td className="mono">{c.target}</td>
                  <td>{c.status === 'ok' ? <Status kind="good">OK</Status> : c.status === 'failed' ? <Status kind="critical">Failed</Status> : <Status kind="off">Waiting</Status>}</td>
                  <td className="dim">{c.detail || '–'}</td>
                  <td className="num nw">{c.latency_ms == null ? '–' : `${c.latency_ms.toFixed(0)} ms`}</td>
                  <td className="num nw">{c.cert_expires ? new Date(c.cert_expires).toLocaleDateString() : '–'}</td>
                  <td className="num nw">{ago(c.last_run_at)}</td>
                  {canWrite && <td className="num"><button className="btn small danger" onClick={() => setDeleting(c)}>Delete</button></td>}
                </tr>
              ))}</tbody>
            </table></div>
          )}
        </section>
        {canWrite && (
          <Card className="s12" title="Add check">
            <form className="form" onSubmit={submit}>
              {error && <div className="flash" role="alert">{error}</div>}
              <div className="row even">
                <label className="field">Type<select className="input" value={kind} onChange={e => setKind(e.target.value as ServiceCheck['kind'])}>{Object.entries(CHECK_KINDS).map(([k, text]) => <option key={k} value={k}>{text}</option>)}</select></label>
                <label className="field">Name<input className="input" required maxLength={128} value={name} onChange={e => setName(e.target.value)} /></label>
              </div>
              <div className="row">
                <label className="field">Target<input className="input" required spellCheck={false} placeholder={PLACEHOLDER[kind]} value={target} onChange={e => setTarget(e.target.value)} /></label>
                <label className="field">Every (s)<input className="input" required type="number" min={10} max={86400} value={interval} onChange={e => setIntervalValue(e.target.value)} /></label>
              </div>
              {(kind === 'http' || kind === 'dns') && <label className="field">{kind === 'http' ? 'Expected status' : 'Expected address'} <span className="hint">Optional.</span><input className="input" spellCheck={false} value={expect} onChange={e => setExpect(e.target.value)} /></label>}
              <div className="form-actions"><button className="btn primary" disabled={create.isPending}>Add check</button></div>
            </form>
          </Card>
        )}
      </div>
      <Confirm open={!!deleting} title={`Delete ${deleting?.name}?`} body="The check stops running." confirm="Delete check" busy={remove.isPending} onConfirm={() => deleting && remove.mutate(deleting)} onCancel={() => setDeleting(null)} />
    </>
  )
}

export function Groups() {
  usePageTitle('Device groups')
  const queryClient = useQueryClient()
  const groups = useQuery({ queryKey: ['groups'], queryFn: () => api.get<DeviceGroup[]>('/groups') })
  const devices = useQuery({ queryKey: ['devices'], queryFn: () => api.get<Device[]>('/devices') })
  const [editing, setEditing] = useState<DeviceGroup | null>(null)
  const [name, setName] = useState('')
  const [members, setMembers] = useState<string[]>([])
  const [error, setError] = useState('')
  const [deleting, setDeleting] = useState<DeviceGroup | null>(null)
  const refresh = () => queryClient.invalidateQueries({ queryKey: ['groups'] })
  const reset = () => { setEditing(null); setName(''); setMembers([]) }
  const save = useMutation({
    mutationFn: () => (editing ? api.put(`/groups/${editing.id}`, { name, devices: members }) : api.post('/groups', { name, devices: members })),
    onSuccess: () => { reset(); setError(''); refresh() },
    onError: e => setError(e.message),
  })
  const remove = useMutation({ mutationFn: (g: DeviceGroup) => api.delete(`/groups/${g.id}`), onSuccess: () => { setDeleting(null); refresh() }, onError: () => setDeleting(null) })
  return (
    <>
      <div className="head"><h1>Device groups<span className="sub">Limit a user to some devices: make a group here, then choose it for them on the Users page.</span></h1></div>
      <div className="grid">
        <section className="card s12">
          {groups.data?.length === 0 && <p className="dim">No groups yet.</p>}
          {!!groups.data?.length && (
            <div className="tbl"><table>
              <thead><tr><th>Group</th><th className="num">Devices</th><th /></tr></thead>
              <tbody>{groups.data.map(g => (
                <tr key={g.id}>
                  <td><strong>{g.name}</strong></td><td className="num">{count(g.devices.length)}</td>
                  <td className="num"><div className="actions" style={{ justifyContent: 'flex-end' }}>
                    <button className="btn small" onClick={() => { setEditing(g); setName(g.name); setMembers(g.devices) }}>Edit</button>
                    <button className="btn small danger" onClick={() => setDeleting(g)}>Delete</button>
                  </div></td>
                </tr>
              ))}</tbody>
            </table></div>
          )}
        </section>
        <Card className="s12" title={editing ? `Edit ${editing.name}` : 'Add group'}>
          <form className="form" onSubmit={e => { e.preventDefault(); setError(''); save.mutate() }}>
            {error && <div className="flash" role="alert">{error}</div>}
            <label className="field">Name<input className="input" required maxLength={128} value={name} onChange={e => setName(e.target.value)} /></label>
            <fieldset className="checks">
              <legend>Devices</legend>
              {devices.data?.map(d => (
                <label className="check" key={d.id} style={{ fontWeight: 400 }}>
                  <input type="checkbox" checked={members.includes(d.id)} onChange={e => setMembers(m => (e.target.checked ? [...m, d.id] : m.filter(x => x !== d.id)))} />
                  {d.display_name || d.sys_name || d.host}
                </label>
              ))}
            </fieldset>
            <div className="form-actions">
              <button className="btn primary" disabled={save.isPending}>{editing ? 'Save group' : 'Add group'}</button>
              {editing && <button type="button" className="btn" onClick={reset}>Cancel</button>}
            </div>
          </form>
        </Card>
      </div>
      <Confirm open={!!deleting} title={`Delete ${deleting?.name}?`} body="Users limited to this group lose access to its devices." confirm="Delete group" busy={remove.isPending} onConfirm={() => deleting && remove.mutate(deleting)} onCancel={() => setDeleting(null)} />
    </>
  )
}

const REPORTS = {
  availability: { label: 'Availability', note: 'How much of the time each device answered. Downtime is an estimate from poll results.' },
  capacity: { label: 'Capacity forecast', note: 'A straight line through 14 days of hourly peaks, projected ahead. A rough estimate, so use it to decide what to look at.' },
  billing: { label: 'Traffic billing', note: '95th percentile from 5-minute rates, as transit is commonly billed.' },
} as const

// Mails a report to an email channel on a schedule. Administrators only, since channels are.
function ReportSchedules({ kind, days }: { kind: keyof typeof REPORTS; days: string }) {
  const queryClient = useQueryClient()
  const schedules = useQuery({ queryKey: ['report-schedules'], queryFn: () => api.get<ReportSchedule[]>('/report-schedules') })
  const channels = useQuery({ queryKey: ['channels'], queryFn: () => api.get<Channel[]>('/channels') })
  const email = channels.data?.filter(c => c.kind === 'email') ?? []
  const [frequency, setFrequency] = useState('weekly')
  const [channel, setChannel] = useState('')
  const [error, setError] = useState('')
  const refresh = () => queryClient.invalidateQueries({ queryKey: ['report-schedules'] })
  const add = useMutation({
    mutationFn: () => api.post('/report-schedules', { report: kind, days: Number(days), frequency, channel_id: channel || email[0]?.id }),
    onSuccess: () => { setError(''); refresh() },
    onError: e => setError(e.message),
  })
  const remove = useMutation({ mutationFn: (s: ReportSchedule) => api.delete(`/report-schedules/${s.id}`), onSuccess: refresh, onError: e => setError(e.message) })
  return (
    <Card className="print-hide" title="Send by email" note="Sent as a CSV file to an email notification channel.">
      {error && <div className="flash" role="alert">{error}</div>}
      {channels.data && email.length === 0 && <p className="dim">Add an email channel under Alerts first.</p>}
      {!!schedules.data?.length && (
        <div className="tbl"><table>
          <thead><tr><th>Report</th><th>How often</th><th className="num">Period</th><th className="num">Next</th><th>Last result</th><th /></tr></thead>
          <tbody>{schedules.data.map(s => (
            <tr key={s.id}>
              <td>{REPORTS[s.report as keyof typeof REPORTS]?.label ?? s.report}</td>
              <td>{s.frequency}</td>
              <td className="num">{s.days} days</td>
              <td className="num nw">{new Date(s.next_run_at).toLocaleDateString()}</td>
              <td>{s.last_error ? <Status kind="critical">{s.last_error}</Status> : s.last_run_at ? <Status kind="good">Sent</Status> : <span className="dim">Not yet sent</span>}</td>
              <td className="table-actions"><button className="btn small" onClick={() => remove.mutate(s)}>Stop</button></td>
            </tr>
          ))}</tbody>
        </table></div>
      )}
      {email.length > 0 && (
        <form className="row" style={{ marginTop: 12 }} onSubmit={e => { e.preventDefault(); add.mutate() }}>
          <label className="field">How often<select className="input" value={frequency} onChange={e => setFrequency(e.target.value)}><option value="daily">Daily</option><option value="weekly">Weekly</option><option value="monthly">Monthly</option></select></label>
          <label className="field">Send to<select className="input" value={channel} onChange={e => setChannel(e.target.value)}>{email.map(c => <option key={c.id} value={c.id}>{c.name}</option>)}</select></label>
          <div className="form-actions"><button className="btn" disabled={add.isPending}>Schedule {REPORTS[kind].label.toLowerCase()}</button></div>
        </form>
      )}
    </Card>
  )
}

export function Reports({ isAdmin }: { isAdmin: boolean }) {
  usePageTitle('Reports')
  const [kind, setKind] = useState<keyof typeof REPORTS>('availability')
  const [days, setDays] = useState('30')
  const report = useQuery({ queryKey: ['report', kind, days], queryFn: () => api.get<{ columns: string[]; rows: string[][] }>(`/reports/${kind}?days=${days}`) })
  return (
    <>
      <div className="head">
        <h1>Reports<span className="sub">{REPORTS[kind].note}</span></h1>
        <select className="btn" aria-label={kind === 'capacity' ? 'Days ahead' : 'Period'} value={days} onChange={e => setDays(e.target.value)}>
          {[7, 30, 90, 365].map(d => <option key={d} value={d}>{kind === 'capacity' ? `${d} days ahead` : `Last ${d} days`}</option>)}
        </select>
        <a className="btn" href={`/api/v1/reports/${kind}?days=${days}&format=csv`}>Download CSV</a>
        <button className="btn" onClick={() => window.print()}>Print or save as PDF</button>
      </div>
      <section className="card">
        <div className="subtabs" role="group" aria-label="Report">
          {Object.entries(REPORTS).map(([k, r]) => <button key={k} aria-pressed={k === kind} onClick={() => setKind(k as keyof typeof REPORTS)}>{r.label}</button>)}
        </div>
        {report.isPending && <p role="status">Building the report…</p>}
        {report.isError && <div className="notice" role="alert">{report.error.message}</div>}
        {report.data?.rows.length === 0 && <p className="dim">Not enough history yet.</p>}
        {kind === 'availability' && !!report.data?.rows.length && <DowntimeChart rows={report.data.rows} days={Number(days)} />}
        {!!report.data?.rows.length && (
          <div className="tbl"><table>
            <thead><tr>{report.data.columns.map(c => <th key={c}>{c}</th>)}</tr></thead>
            <tbody>{report.data.rows.map((row, i) => <tr key={i}>{row.map((cell, j) => <td key={j} className={/^-?[0-9.]+$/.test(cell) ? 'num' : ''}>{cell}</td>)}</tr>)}</tbody>
          </table></div>
        )}
      </section>
      {isAdmin && <ReportSchedules kind={kind} days={days} />}
      <div className="grid" style={{ marginTop: 14 }}><TopTalkers /></div>
    </>
  )
}

const WIDGETS: Record<string, { title: string; w: number; h: number }> = {
  traffic: { title: 'Traffic', w: 8, h: 9 },
  alerts: { title: 'Active alerts', w: 12, h: 7 },
  alert_history: { title: 'Alerts raised', w: 4, h: 9 },
  events: { title: 'Recent events', w: 4, h: 9 },
  ports: { title: 'Busiest ports', w: 6, h: 8 },
  down: { title: 'Devices down', w: 6, h: 8 },
  checks: { title: 'Failing service checks', w: 6, h: 8 },
}

function Widget({ type, range }: { type: string; range: Range }) {
  const enabled = (t: string) => t === type
  const traffic = useQuery({ queryKey: ['overview-traffic', range], queryFn: () => api.get<RangeResult>(`/overview/traffic?range=${range}`), refetchInterval: 30_000, enabled: enabled('traffic'), placeholderData: p => p })
  const alerts = useQuery({ queryKey: ['alerts'], queryFn: () => api.get<Alert[]>('/alerts'), refetchInterval: 15_000, enabled: enabled('alerts') })
  const overview = useQuery({ queryKey: ['overview'], queryFn: () => api.get<Overview>('/overview'), refetchInterval: 15_000, enabled: ['events', 'ports', 'down'].includes(type) })
  const checks = useQuery({ queryKey: ['checks'], queryFn: () => api.get<ServiceCheck[]>('/checks'), refetchInterval: 15_000, enabled: enabled('checks') })
  let body: ReactNode = null
  if (type === 'traffic') body = <div className="fill-chart"><UPlotChart data={traffic.data} colors={['--series-1', '--series-2']} fmt={bits} area label="Traffic over time" /></div>
  if (type === 'alert_history') body = <div className="fill-chart"><AlertsRaisedBody /></div>
  if (type === 'alerts') body = alerts.data?.length ? <AlertTable alerts={alerts.data} canAck={false} /> : <p className="dim">Nothing needs attention.</p>
  if (type === 'events') body = <Events events={overview.data?.events ?? []} showDevice />
  if (type === 'ports') {
    body = (
      <div className="bars">
        {overview.data?.busiest_ports.map(p => {
          const percent = (Math.max(p.in_bps, p.out_bps) / p.speed_bps) * 100
          return <div className="bar-row" key={p.id}><Link to={`/devices/${p.device_id}/ports/${p.id}`}>{p.device_name} {p.name}</Link><div className="bar-track"><div className="bar-fill" style={{ width: `${Math.min(100, percent)}%` }} /></div><span className="val">{percent.toFixed(0)}%</span></div>
        })}
      </div>
    )
  }
  if (type === 'down') body = overview.data?.down.length ? <ul className="plain">{overview.data.down.map(d => <li key={d.id}><Link to={`/devices/${d.id}`}>{d.display_name || d.sys_name || d.host}</Link></li>)}</ul> : <p className="dim">All devices are responding.</p>
  if (type === 'checks') {
    const failing = checks.data?.filter(c => c.status === 'failed') ?? []
    body = failing.length ? <ul className="plain">{failing.map(c => <li key={c.id}><strong>{c.name}</strong>: {c.detail}</li>)}</ul> : <p className="dim">All service checks are passing.</p>
  }
  return <>{body}</>
}

interface Placed {
  id: string
  widget: string
  x: number
  y: number
  w: number
  h: number
}

const STARTER: Placed[] = [
  { id: 'a', widget: 'alerts', x: 0, y: 0, w: 12, h: 7 },
  { id: 'b', widget: 'traffic', x: 0, y: 7, w: 8, h: 9 },
  { id: 'c', widget: 'events', x: 8, y: 7, w: 4, h: 9 },
]

export function MyDashboard() {
  usePageTitle('My dashboard')
  const saved = useQuery({ queryKey: ['dashboard'], queryFn: () => api.get<Placed[]>('/account/dashboard'), refetchOnWindowFocus: false })
  const [edited, setEdited] = useState<Placed[] | null>(null)
  const items = edited ?? (saved.data ? (saved.data.length ? saved.data : STARTER) : null)
  const [range, setRange] = useState<Range>('1h')
  const [adding, setAdding] = useState('')
  const { width, containerRef, mounted } = useContainerWidth()
  const persist = useMutation({ mutationFn: (next: Placed[]) => api.put('/account/dashboard', next) })
  const update = (next: Placed[]) => { setEdited(next); persist.mutate(next) }
  const narrow = width > 0 && width < 900
  const placed = items ?? []
  const layout: Layout = (narrow ? placed.map((p, i) => ({ ...p, x: 0, y: i * 10, w: 12 })) : placed).map(p => ({ i: p.id, x: p.x, y: p.y, w: p.w, h: p.h, minW: 3, minH: 4 }))
  function addWidget(widget: string) {
    if (!widget) return
    const size = WIDGETS[widget]
    const bottom = placed.reduce((m, p) => Math.max(m, p.y + p.h), 0)
    update([...placed, { id: crypto.randomUUID(), widget, x: 0, y: bottom, w: size.w, h: size.h }])
    setAdding('')
  }
  return (
    <>
      <div className="head">
        <h1>My dashboard<span className="sub">Drag a card by its title to move it, or its corner to resize. Saved to your account.</span></h1>
        <RangeSelect value={range} onChange={setRange} />
        <select className="btn" aria-label="Add a widget" value={adding} onChange={e => addWidget(e.target.value)}>
          <option value="">Add widget…</option>
          {Object.entries(WIDGETS).map(([k, w]) => <option key={k} value={k}>{w.title}</option>)}
        </select>
      </div>
      {persist.isError && <div className="notice" role="alert">Your layout couldn't be saved: {persist.error.message}</div>}
      <div ref={containerRef as React.Ref<HTMLDivElement>}>
        {mounted && width > 0 && items && (
          <ReactGridLayout
            width={width}
            layout={layout}
            gridConfig={{ cols: 12, rowHeight: 30, margin: [14, 14], containerPadding: [0, 0] }}
            dragConfig={{ enabled: !narrow, handle: '.card-head', cancel: 'button' }}
            resizeConfig={{ enabled: !narrow, handles: ['se'] }}
            onLayoutChange={next => {
              if (narrow) return
              const merged = placed.map(p => {
                const found = next.find(n => n.i === p.id)
                return found ? { ...p, x: found.x, y: found.y, w: found.w, h: found.h } : p
              })
              if (JSON.stringify(merged) !== JSON.stringify(placed)) update(merged)
            }}
            compactor={verticalCompactor}
          >
            {placed.map(p => (
              <div key={p.id}>
                <section className="card widget">
                  <div className="card-head" style={{ cursor: 'grab' }}>
                    <h2>{WIDGETS[p.widget]?.title ?? p.widget}</h2>
                    <button className="btn small" aria-label={`Remove ${WIDGETS[p.widget]?.title}`} onClick={() => update(placed.filter(x => x.id !== p.id))}>Remove</button>
                  </div>
                  <div className="widget-body"><Widget type={p.widget} range={range} /></div>
                </section>
              </div>
            ))}
          </ReactGridLayout>
        )}
      </div>
    </>
  )
}
