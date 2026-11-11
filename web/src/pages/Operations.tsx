import { BellRing, History, Pencil, Plus, Radio, Terminal } from 'lucide-react'
import { CustomReportView, ReportBuilder, useCustomReports, type CustomReport } from '../components/ReportBuilder'
import { Drawer } from '../components/Drawer'
import { LogViewer } from '../components/LogViewer'
import { DowntimeChart } from '../components/DowntimeChart'
import { TopTalkers } from '../components/TopTalkers'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { useState } from 'react'
import { Link, useSearchParams } from 'react-router-dom'
import { Card, Confirm, Meter, Status, usePageTitle } from '../components/ui'
import { api } from '../lib/api'
import { ago } from '../lib/format'
import type { Channel, FleetEntity, ReportSchedule, ServiceCheck, TrapEntry } from '../lib/types'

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


const LOG_TABS = [
  { key: 'events', label: 'Event log', icon: History },
  { key: 'syslog', label: 'Syslog', icon: Terminal },
  { key: 'alerts', label: 'Alert log', icon: BellRing },
  { key: 'traps', label: 'SNMP traps', icon: Radio },
] as const

export function SyslogHelp({ isAdmin }: { isAdmin?: boolean }) {
  return <>No messages yet. Point your devices' syslog at this server{isAdmin && <>, after turning it on in <Link to="/settings/syslog">Settings, Syslog</Link></>}.</>
}

export function Logs({ isAdmin }: { isAdmin: boolean }) {
  usePageTitle('Logs')
  const [params, setParams] = useSearchParams()
  const view = LOG_TABS.find(t => t.key === params.get('view'))?.key ?? 'events'
  const traps = useQuery({ queryKey: ['traps'], queryFn: () => api.get<TrapEntry[]>('/traps'), refetchInterval: 15_000, enabled: view === 'traps' })
  return (
    <>
      <div className="head"><h1>Logs<span className="sub">What changed, what your devices said, and what raised an alert.</span></h1></div>
      <nav className="device-tabs" aria-label="Log type">
        {LOG_TABS.map(t => <button type="button" key={t.key} aria-current={t.key === view ? 'page' : undefined} onClick={() => setParams({ view: t.key })}><t.icon size={15} aria-hidden="true" />{t.label}</button>)}
      </nav>
      {view === 'events' && <LogViewer kind="events" />}
      {view === 'syslog' && <LogViewer kind="syslog" emptyHelp={<SyslogHelp isAdmin={isAdmin} />} />}
      {view === 'alerts' && <LogViewer kind="alerts" />}
      {view === 'traps' && (
        <section className="panel">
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
        </section>
      )}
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
  const [adding, setAdding] = useState(false)
  const [now] = useState(() => Date.now())
  const refresh = () => queryClient.invalidateQueries({ queryKey: ['checks'] })
  const create = useMutation({
    mutationFn: () => api.post('/checks', { name, kind, target, interval_s: Number(interval), expect }),
    onSuccess: () => { setName(''); setTarget(''); setExpect(''); setError(''); setAdding(false); refresh() },
    onError: e => setError(e.message),
  })
  const remove = useMutation({ mutationFn: (c: ServiceCheck) => api.delete(`/checks/${c.id}`), onSuccess: () => { setDeleting(null); refresh() }, onError: () => setDeleting(null) })
  return (
    <>
      <div className="page-head">
        <div>
          <h1>Service checks</h1>
          <p>Tested from this server: websites, ports, DNS names and certificate expiry. A failing check raises an alert like any device.</p>
        </div>
        {canWrite && <button type="button" className="btn primary" onClick={() => { setError(''); setAdding(true) }}><Plus size={15} aria-hidden="true" /> Add check</button>}
      </div>
      {checks.isError && <div className="notice" role="alert">{checks.error.message}</div>}
      {checks.data && (
        <ul className="slist static" aria-label="Service checks">
          {checks.data.length === 0 && <li className="slist-empty">No checks. Add one to be told when a website, port or DNS name stops answering, or a certificate is about to expire.</li>}
          {checks.data.map(c => {
            const days = c.cert_expires ? Math.round((new Date(c.cert_expires).getTime() - now) / 86_400_000) : null
            return (
              <li key={c.id} className="slist-row">
                <div><span className="slist-name">{c.name}</span><span className="slist-sub">{c.kind.toUpperCase()} <span className="mono">{c.target}</span></span></div>
                <div className="slist-facts">{c.status === 'failed' ? (c.detail || 'Failing') : [c.latency_ms != null && `${c.latency_ms.toFixed(0)} ms`, days != null && `certificate ${days < 0 ? 'expired' : `valid ${days} more days`}`].filter(Boolean).join(', ') || 'Waiting for its first run'}</div>
                <div className="slist-flags">
                  {c.status === 'failed' && <span className="flag warn">Failing</span>}
                  {c.status !== 'failed' && days != null && days < 21 && <span className="flag warn">Certificate ends soon</span>}
                </div>
                <div className="slist-side">
                  <span className="slist-when" title="Last run">{c.last_run_at ? ago(c.last_run_at) : 'Not run yet'}</span>
                  {canWrite && <button type="button" className="btn small" onClick={() => setDeleting(c)}>Delete</button>}
                </div>
              </li>
            )
          })}
        </ul>
      )}
      <Drawer open={adding} onClose={() => setAdding(false)} onSubmit={() => { setError(''); create.mutate() }} title="Add check"
        sub="It runs from this server, and alerts like any device when it fails."
        footer={<><button className="btn primary" disabled={create.isPending}>Add check</button><button type="button" className="btn" onClick={() => setAdding(false)}>Cancel</button></>}>
        {error && <div className="flash" role="alert">{error}</div>}
        <label className="field">Type<select className="input" value={kind} onChange={e => setKind(e.target.value as ServiceCheck['kind'])}>{Object.entries(CHECK_KINDS).map(([k, text]) => <option key={k} value={k}>{text}</option>)}</select></label>
        <label className="field">Name<input className="input" required autoFocus maxLength={128} value={name} onChange={e => setName(e.target.value)} /></label>
        <label className="field">Target<input className="input" required spellCheck={false} placeholder={PLACEHOLDER[kind]} value={target} onChange={e => setTarget(e.target.value)} /></label>
        <label className="field">Every (seconds)<input className="input" required type="number" min={10} max={86400} value={interval} onChange={e => setIntervalValue(e.target.value)} /></label>
        {(kind === 'http' || kind === 'dns') && <label className="field">{kind === 'http' ? 'Expected status' : 'Expected address'}<input className="input" spellCheck={false} value={expect} onChange={e => setExpect(e.target.value)} placeholder="Optional" /></label>}
      </Drawer>
      <Confirm open={!!deleting} title={`Delete ${deleting?.name}?`} body="The check stops running." confirm="Delete check" busy={remove.isPending} onConfirm={() => deleting && remove.mutate(deleting)} onCancel={() => setDeleting(null)} />
    </>
  )
}

const REPORTS = {
  summary: { label: 'Summary', note: 'How the network did: availability, problems, alerts, changes, and ports filling up. Print it, or send it each week.' },
  availability: { label: 'Availability', note: 'How much of the time each device answered. Downtime is an estimate from poll results.' },
  capacity: { label: 'Capacity forecast', note: 'A straight line through 14 days of hourly peaks, projected ahead. A rough estimate, so use it to decide what to look at.' },
  billing: { label: 'Traffic billing', note: '95th percentile from 5-minute rates, as transit is commonly billed.' },
} as const

// The summary, a section at a time, for reading or printing rather than sorting.
function SummaryView({ rows, days }: { rows: string[][]; days: string }) {
  const sections = new Map<string, string[][]>()
  for (const row of rows) sections.set(row[0], [...(sections.get(row[0]) ?? []), row])
  const [today] = useState(() => new Date().toLocaleDateString(undefined, { day: 'numeric', month: 'long', year: 'numeric' }))
  return (
    <div className="summary">
      <p className="summary-when">Network summary, the last {days} days to {today}</p>
      {[...sections].slice(0, 1).map(([section, items]) => (
        <dl key={section} className="summary-figures" aria-label={section}>
          {items.map((row, i) => {
            const [figure, detail] = row[2].split(/ \((.*)\)$/)
            return <div key={i}><dt>{row[1]}</dt><dd>{figure}</dd>{detail && <dd className="more">{detail}</dd>}</div>
          })}
        </dl>
      ))}
      <div className="summary-columns">
        {[...sections].slice(1).map(([section, items]) => (
          <section key={section} className="summary-section">
            <h3>{section}</h3>
            <dl>
              {items.map((row, i) => <div key={i}><dt>{row[1]}</dt><dd>{row[2]}</dd></div>)}
            </dl>
          </section>
        ))}
      </div>
    </div>
  )
}

// Sends a report on a schedule, by email or to Telegram. Administrators only, since channels are.
function ReportSchedules({ kind, days, custom }: { kind: keyof typeof REPORTS | 'custom'; days: string; custom?: CustomReport }) {
  const queryClient = useQueryClient()
  const schedules = useQuery({ queryKey: ['report-schedules'], queryFn: () => api.get<ReportSchedule[]>('/report-schedules') })
  const channels = useQuery({ queryKey: ['channels'], queryFn: () => api.get<Channel[]>('/channels') })
  const email = channels.data?.filter(c => c.kind === 'email' || c.kind === 'telegram') ?? []
  const [frequency, setFrequency] = useState('weekly')
  const [channel, setChannel] = useState('')
  const [error, setError] = useState('')
  const refresh = () => queryClient.invalidateQueries({ queryKey: ['report-schedules'] })
  const add = useMutation({
    mutationFn: () => api.post('/report-schedules', { report: kind, custom_report_id: custom?.id ?? '', days: Number(days), frequency, channel_id: channel || email[0]?.id }),
    onSuccess: () => { setError(''); refresh() },
    onError: e => setError(e.message),
  })
  const remove = useMutation({ mutationFn: (s: ReportSchedule) => api.delete(`/report-schedules/${s.id}`), onSuccess: refresh, onError: e => setError(e.message) })
  return (
    <Card className="print-hide" title="Send on a schedule" note={kind === 'summary' ? 'Telegram gets the summary as a message with the CSV file after it; email gets it as the message with the file attached.' : 'Sent as a CSV file to an email or Telegram channel.'}>
      {error && <div className="flash" role="alert">{error}</div>}
      {channels.data && email.length === 0 && <p className="dim">Add an email or Telegram channel under Alerts first.</p>}
      {!!schedules.data?.length && (
        <div className="tbl"><table>
          <thead><tr><th>Report</th><th>How often</th><th className="num">Period</th><th className="num">Next</th><th>Last result</th><th /></tr></thead>
          <tbody>{schedules.data.map(s => (
            <tr key={s.id}>
              <td>{s.report === 'custom' ? s.custom_name : REPORTS[s.report as keyof typeof REPORTS]?.label ?? s.report}</td>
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
          <label className="field">Send to<select className="input" value={channel} onChange={e => setChannel(e.target.value)}>{email.map(c => <option key={c.id} value={c.id}>{c.name} ({c.kind === 'telegram' ? 'Telegram' : 'email'})</option>)}</select></label>
          <div className="form-actions"><button className="btn" disabled={add.isPending}>Schedule {kind === 'custom' ? custom?.name : REPORTS[kind].label.toLowerCase()}</button></div>
        </form>
      )}
    </Card>
  )
}

export function Reports({ canSchedule, canBuild, canGroups }: { canSchedule: boolean; canBuild: boolean; canGroups: boolean }) {
  usePageTitle('Reports')
  const [kind, setKind] = useState<keyof typeof REPORTS | 'custom'>('summary')
  const [days, setDays] = useState('30')
  const custom = useCustomReports()
  const [chosen, setChosen] = useState('')
  const [building, setBuilding] = useState<CustomReport | 'new' | null>(null)
  const selected = custom.data?.reports.find(r => r.id === chosen) ?? custom.data?.reports[0]
  const report = useQuery({ queryKey: ['report', kind, days], queryFn: () => api.get<{ columns: string[]; rows: string[][] }>(`/reports/${kind}?days=${days}`), enabled: kind !== 'custom' })
  const csv = kind === 'custom' ? (selected ? `/api/v1/reports/custom/${selected.id}?days=${days}&format=csv` : '') : `/api/v1/reports/${kind}?days=${days}&format=csv`
  return (
    <>
      <div className="head">
        <h1>Reports<span className="sub">{kind === 'custom' ? 'Reports put together from a menu of columns, for every device, a group or a chosen few.' : REPORTS[kind].note}</span></h1>
        <select className="btn" aria-label={kind === 'capacity' ? 'Days ahead' : 'Period'} value={days} onChange={e => setDays(e.target.value)}>
          {[7, 30, 90, 365].map(d => <option key={d} value={d}>{kind === 'capacity' ? `${d} days ahead` : `Last ${d} days`}</option>)}
        </select>
        <Link className="btn" to="/reports/downtime">Downtime calendar</Link>
        {csv && <a className="btn" href={csv}>Download CSV</a>}
        <button className="btn" onClick={() => window.print()}>Print or save as PDF</button>
      </div>
      <section className="card">
        <div className="subtabs" role="group" aria-label="Report">
          {Object.entries(REPORTS).map(([k, r]) => <button key={k} aria-pressed={k === kind} onClick={() => setKind(k as keyof typeof REPORTS)}>{r.label}</button>)}
          <button aria-pressed={kind === 'custom'} onClick={() => setKind('custom')}>Your reports</button>
        </div>
        {kind === 'custom' && custom.data && (
          <>
            <div className="custom-reports-bar print-hide">
              {custom.data.reports.length > 0 && (
                <label className="sr-label" htmlFor="custom-report">Report</label>
              )}
              {custom.data.reports.length > 0 && (
                <select id="custom-report" className="input" style={{ maxWidth: 320 }} value={selected?.id ?? ''} onChange={e => setChosen(e.target.value)}>
                  {custom.data.reports.map(r => <option key={r.id} value={r.id}>{r.name}</option>)}
                </select>
              )}
              {canBuild && selected && <button type="button" className="btn" onClick={() => setBuilding(selected)}><Pencil size={14} aria-hidden="true" /> Change</button>}
              {canBuild && <button type="button" className="btn primary" onClick={() => setBuilding('new')}><Plus size={15} aria-hidden="true" /> New report</button>}
            </div>
            {custom.data.reports.length === 0 && <p className="dim">No reports of your own yet. {canBuild ? 'Put one together from the columns you need, for the devices you choose.' : 'Someone who can make reports can put one together for you.'}</p>}
            {selected && <><p className="summary-when">{selected.name}, the last {days} days</p><CustomReportView report={selected} days={days} /></>}
          </>
        )}
        {kind !== 'custom' && report.isPending && <p role="status">Building the report…</p>}
        {kind !== 'custom' && report.isError && <div className="notice" role="alert">{report.error.message}</div>}
        {kind !== 'custom' && report.data?.rows.length === 0 && <p className="dim">Not enough history yet.</p>}
        {kind === 'summary' && !!report.data?.rows.length && <SummaryView rows={report.data.rows} days={days} />}
        {kind === 'availability' && !!report.data?.rows.length && <DowntimeChart rows={report.data.rows} days={Number(days)} />}
        {kind !== 'summary' && kind !== 'custom' && !!report.data?.rows.length && (
          <div className="tbl"><table>
            <thead><tr>{report.data.columns.map(c => <th key={c}>{c}</th>)}</tr></thead>
            <tbody>{report.data.rows.map((row, i) => <tr key={i}>{row.map((cell, j) => <td key={j} className={/^-?[0-9.]+$/.test(cell) ? 'num' : ''}>{cell}</td>)}</tr>)}</tbody>
          </table></div>
        )}
      </section>
      {canSchedule && (kind !== 'custom' || selected) && <ReportSchedules kind={kind} days={days} custom={kind === 'custom' ? selected : undefined} />}
      {building && custom.data && <ReportBuilder key={building === 'new' ? 'new' : building.id} report={building === 'new' ? null : building} columns={custom.data.columns} canGroups={canGroups} onClose={() => setBuilding(null)} onSaved={id => { setChosen(id); setBuilding(null) }} />}
      <div className="grid" style={{ marginTop: 14 }}><TopTalkers /></div>
    </>
  )
}

