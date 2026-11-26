import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { ChevronDown, ChevronRight, CircleCheck, Download } from 'lucide-react'
import { useState } from 'react'
import { Link } from 'react-router-dom'
import { Confirm, Status, usePageTitle } from '../components/ui'
import { api } from '../lib/api'
import { brandName } from '../lib/brand'
import { ago, count } from '../lib/format'

interface Fault { id: string; source: 'server' | 'browser' | 'crash'; level: 'error' | 'warning'; title: string; detail: string; version: string; count: number; first_seen: string; last_seen: string; resolved_at: string | null }
interface Report { id: string; organization: string; username: string; description: string; page: string; version: string; browser: string; created_at: string; closed_at: string | null }
interface Model { sys_object_id: string; description: string; profile: string; vendor: string; devices: number; readings: number }
interface Health { version: string; started_at: string; recording: boolean; faults: Fault[]; reports: Report[]; unsupported: Model[] }
interface Past { faults: Fault[]; reports: Report[] }

const SOURCE = { server: 'Server', browser: "Someone's browser", crash: 'Crash' }
const SUPPORT_FILE = '/api/v1/platform/health/support-file'

function FaultRow({ fault, onFixed, busy }: { fault: Fault; onFixed?: () => void; busy?: boolean }) {
  const [open, setOpen] = useState(false)
  const Arrow = open ? ChevronDown : ChevronRight
  return (
    <li className={`health-fault${open ? ' open' : ''}`}>
      <button type="button" className="health-fault-head" aria-expanded={open} onClick={() => setOpen(!open)}>
        <Arrow size={16} aria-hidden="true" />
        <span className="health-fault-title">{fault.title}</span>
        <span className="health-fault-facts">
          {SOURCE[fault.source]} · {fault.count === 1 ? 'once' : `${count(fault.count)} times`} · {ago(fault.last_seen)}
        </span>
        {fault.source === 'crash' ? <Status kind="critical">Crash</Status> : fault.level === 'error' ? <Status kind="serious">Error</Status> : <Status kind="warning">Warning</Status>}
      </button>
      {open && (
        <div className="health-fault-body">
          <p className="dim">First seen {ago(fault.first_seen)}{fault.version && fault.version !== 'dev' ? `, last on version ${fault.version}` : ''}.{fault.resolved_at ? ` Marked fixed ${ago(fault.resolved_at)}.` : ''} Below is the latest time it happened.</p>
          {fault.detail ? <pre className="health-detail">{fault.detail}</pre> : <p className="dim">Nothing more was recorded.</p>}
          {onFixed && <button type="button" className="btn small" disabled={busy} onClick={onFixed}>Mark fixed</button>}
        </div>
      )}
    </li>
  )
}

export function SystemHealth() {
  usePageTitle('System health')
  const queryClient = useQueryClient()
  const [clearing, setClearing] = useState(false)
  const [showPast, setShowPast] = useState(false)
  const health = useQuery({ queryKey: ['system-health'], queryFn: () => api.get<Health>('/platform/health'), refetchInterval: 30_000 })
  const past = useQuery({ queryKey: ['system-health', 'past'], queryFn: () => api.get<Past>('/platform/health/fixed'), enabled: showPast })
  const refresh = () => queryClient.invalidateQueries({ queryKey: ['system-health'] })
  const fix = useMutation({ mutationFn: (id: string) => api.post(`/platform/health/faults/${id}/resolve`), onSuccess: refresh })
  const fixAll = useMutation({ mutationFn: () => api.post('/platform/health/faults/resolve'), onSuccess: () => { setClearing(false); refresh() }, onError: () => setClearing(false) })
  const close = useMutation({ mutationFn: (id: string) => api.post(`/platform/health/reports/${id}/close`), onSuccess: refresh })
  const data = health.data
  const crashes = data?.faults.filter(f => f.source === 'crash').length ?? 0
  const devices = data?.unsupported.reduce((sum, m) => sum + m.devices, 0) ?? 0

  return (
    <>
      <div className="page-head">
        <div>
          <h1>System health</h1>
          <p>What went wrong inside {brandName()} itself, as opposed to on your network: errors on the server, errors in people's browsers, crashes, and problems people reported. It all stays in this installation unless you send it.</p>
        </div>
        <a className="btn primary" href={SUPPORT_FILE} download><Download size={15} aria-hidden="true" /> Download support file</a>
      </div>
      {health.isPending && <p role="status">Loading…</p>}
      {health.isError && <div className="notice" role="alert">{health.error.message}</div>}
      {[fix, fixAll, close].map((m, i) => m.isError && <div key={i} className="flash" role="alert">{m.error.message}</div>)}

      {data && (
        <>
          <dl className="update-facts health-facts">
            <div><dt>Errors and warnings</dt><dd>{count(data.faults.length - crashes)}</dd><dd className="more">{data.faults.length - crashes === 0 ? 'None open' : 'Each counted once, however often it happens'}</dd></div>
            <div><dt>Crashes</dt><dd>{count(crashes)}</dd><dd className="more">Server started {ago(data.started_at)}</dd></div>
            <div><dt>Reported problems</dt><dd>{count(data.reports.length)}</dd><dd className="more">From “Report a problem” in the account menu</dd></div>
            <div><dt>Models without support</dt><dd>{count(data.unsupported.length)}</dd><dd className="more">{devices === 0 ? 'Every device has a profile' : `${count(devices)} ${devices === 1 ? 'device' : 'devices'}`}</dd></div>
          </dl>

          <section className="health-section">
            <div className="health-section-head">
              <h2>Errors, warnings and crashes</h2>
              {data.faults.length > 0 && <button type="button" className="btn small" onClick={() => setClearing(true)}>Mark all fixed</button>}
            </div>
            {data.faults.length === 0
              ? <p className="health-clear"><CircleCheck size={16} aria-hidden="true" /> Nothing is open. {data.recording ? 'New ones appear here within seconds.' : ''}</p>
              : <ul className="health-list">{data.faults.map(f => <FaultRow key={f.id} fault={f} busy={fix.isPending} onFixed={() => fix.mutate(f.id)} />)}</ul>}
            <p className="hint">One that is marked fixed comes back by itself if it happens again. Fixed ones are kept for 30 days.</p>
          </section>

          <section className="health-section">
            <div className="health-section-head"><h2>Reported problems</h2></div>
            {data.reports.length === 0
              ? <p className="health-clear"><CircleCheck size={16} aria-hidden="true" /> No open reports.</p>
              : (
                <ul className="health-list">
                  {data.reports.map(r => (
                    <li key={r.id} className="health-report">
                      <p className="health-report-text">{r.description}</p>
                      <p className="health-report-facts">
                        {r.username || 'Someone'}{r.organization ? ` (${r.organization})` : ''} · {ago(r.created_at)}{r.page ? <> · on <span className="mono">{r.page}</span></> : null}{r.version && r.version !== 'dev' ? ` · version ${r.version}` : ''}
                      </p>
                      <button type="button" className="btn small" disabled={close.isPending} onClick={() => close.mutate(r.id)}>Close</button>
                    </li>
                  ))}
                </ul>
              )}
          </section>

          <section className="health-section">
            <div className="health-section-head"><h2>Device models without support</h2></div>
            {data.unsupported.length === 0
              ? <p className="health-clear"><CircleCheck size={16} aria-hidden="true" /> Every device that answers is recognised.</p>
              : (
                <>
                  <p className="dim health-lead">{brandName()} doesn't know these models, so they give only standard data: ports, traffic and uptime, without the vendor's own sensors. To get a model supported, record one device of it under <Link to="/settings/profiles">Device support</Link> and send the recording with the support file.</p>
                  <div className="tbl health-models">
                    <table>
                      <thead><tr><th>What the device says it is</th><th>SNMP object ID</th><th className="num">Devices</th><th className="num">Readings each</th></tr></thead>
                      <tbody>
                        {data.unsupported.map(m => <tr key={m.sys_object_id + m.profile}><td>{m.description || '–'}</td><td className="mono nw">{m.sys_object_id}</td><td className="num">{count(m.devices)}</td><td className="num">{count(m.readings)}</td></tr>)}
                      </tbody>
                    </table>
                  </div>
                </>
              )}
          </section>

          <section className="panel health-send">
            <h2 className="panel-title">Sending this to support</h2>
            <p>The support file is a zip of plain text files, so you can read every part before you pass it on. {brandName()} sends nothing by itself.</p>
            <div className="health-inout">
              <div>
                <h3>In the file</h3>
                <ul>
                  <li>The {brandName()} and database versions, and how much is monitored, as counts</li>
                  <li>The errors, warnings and crashes above</li>
                  <li>The reported problems above, without the organization's name</li>
                  <li>Device models: object ID, description and how many</li>
                  <li>Which features are switched on</li>
                </ul>
              </div>
              <div>
                <h3>Not in the file</h3>
                <ul>
                  <li>Passwords, SNMP communities, tokens or keys</li>
                  <li>Device names, addresses or interface descriptions</li>
                  <li>Traffic, graphs or configuration backups</li>
                  <li>The list of users</li>
                </ul>
              </div>
            </div>
            <p className="dim">IP and e-mail addresses inside error messages are replaced. Messages and reports can still hold other words from your network, so look through <span className="mono">errors.json</span> and <span className="mono">reports.json</span> first.</p>
            <div className="form-actions">
              <a className="btn" href={SUPPORT_FILE} download><Download size={15} aria-hidden="true" /> Download support file</a>
              <span className="dim">If the app itself won't open, run <span className="mono">nocone support --out support.zip</span> on the server.</span>
            </div>
          </section>

          <section className="health-section">
            <button type="button" className="btn small" aria-expanded={showPast} onClick={() => setShowPast(!showPast)}>{showPast ? 'Hide' : 'Show'} fixed and closed</button>
            {showPast && past.isError && <div className="notice" role="alert">{past.error.message}</div>}
            {showPast && past.data && (
              past.data.faults.length + past.data.reports.length === 0
                ? <p className="dim health-lead">Nothing has been marked fixed or closed yet.</p>
                : (
                  <ul className="health-list past">
                    {past.data.faults.map(f => <FaultRow key={f.id} fault={f} />)}
                    {past.data.reports.map(r => (
                      <li key={r.id} className="health-report">
                        <p className="health-report-text">{r.description}</p>
                        <p className="health-report-facts">{r.username || 'Someone'}{r.organization ? ` (${r.organization})` : ''} · {ago(r.created_at)} · closed {ago(r.closed_at)}</p>
                      </li>
                    ))}
                  </ul>
                )
            )}
          </section>
        </>
      )}
      <Confirm open={clearing} title="Mark everything fixed?"
        body="The list is cleared. Anything that is still happening comes back the next time it happens, with its count and history."
        confirm="Mark all fixed" busy={fixAll.isPending} onConfirm={() => fixAll.mutate()} onCancel={() => setClearing(false)} />
    </>
  )
}
