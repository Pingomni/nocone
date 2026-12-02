import { UnsupportedDevices } from '../components/UnsupportedDevices'
import { VendorLogo } from '../components/VendorLogo'
import { searchLabel, SEARCH_NOTE } from '../lib/search'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { useEffect, useState } from 'react'
import { Radar } from 'lucide-react'
import { Drawer, DrawerDanger } from '../components/Drawer'
import { Link, useSearchParams } from 'react-router-dom'
import { DataTable } from '../components/DataTable'
import { Card, Confirm, Meter, PortStatus, Status, usePageTitle } from '../components/ui'
import { api } from '../lib/api'
import { ago, bits, count, speed } from '../lib/format'
import { portTypeName } from '../lib/ports'
import type { DiscoveryJob, DiscoverySchedule, Port, ProfileInfo, SearchResult } from '../lib/types'
import { brandName } from '../lib/brand'

const portUse = (p: Port) => (p.speed_bps > 0 ? (Math.max(p.in_bps, p.out_bps) / p.speed_bps) * 100 : 0)

export function Ports() {
  usePageTitle('Ports')
  const [params] = useSearchParams()
  const [query, setQuery] = useState(params.get('q') ?? '')
  const [state, setState] = useState(params.get('state') ?? '')
  const [kind, setKind] = useState('')
  const [duplex, setDuplex] = useState('')
  const [speedBps, setSpeedBps] = useState('')
  const [problems, setProblems] = useState(false)
  const filters = new URLSearchParams({ q: query, state, kind, duplex, speed: speedBps, ...(problems ? { problems: '1' } : {}) })
  const ports = useQuery({
    queryKey: ['ports', filters.toString()],
    queryFn: () => api.get<Port[]>(`/ports?${filters}`),
    refetchInterval: 30_000,
    placeholderData: prev => prev,
  })
  return (
    <>
      <div className="head">
        <h1>Ports<span className="sub">Across all devices, busiest first{ports.data?.length === 500 ? ' · showing the first 500' : ''}</span></h1>
        <input className="input compact" type="search" aria-label="Filter ports" placeholder="Filter by name or description" value={query} onChange={e => setQuery(e.target.value)} />
        <select className="btn" aria-label="Port state" value={state} onChange={e => setState(e.target.value)}>
          <option value="">All states</option><option value="up">Up</option><option value="down">Down</option><option value="disabled">Disabled</option>
        </select>
        <select className="btn" aria-label="Port kind" value={kind} onChange={e => setKind(e.target.value)}>
          <option value="">All kinds</option><option value="physical">Physical</option><option value="vlan">VLAN interfaces (IRB, BD)</option><option value="virtual">All virtual</option>
        </select>
        <select className="btn" aria-label="Port speed" value={speedBps} onChange={e => setSpeedBps(e.target.value)}>
          <option value="">All speeds</option>
          {[[100e6, '100 Mbps'], [1e9, '1 Gbps'], [2.5e9, '2.5 Gbps'], [10e9, '10 Gbps'], [25e9, '25 Gbps'], [40e9, '40 Gbps'], [100e9, '100 Gbps']].map(([v, label]) => <option key={v} value={v}>{label}</option>)}
        </select>
        <select className="btn" aria-label="Port duplex" value={duplex} onChange={e => setDuplex(e.target.value)}>
          <option value="">All duplex</option><option value="full">Full</option><option value="half">Half</option>
        </select>
        <label className="check"><input type="checkbox" checked={problems} onChange={e => setProblems(e.target.checked)} /> With errors or discards</label>
      </div>
      <section className="card">
        {ports.isError && <div className="notice" role="alert">{ports.error.message}</div>}
        {ports.data?.length === 0 && <p className="dim">No ports match.</p>}
        {!!ports.data?.length && (
          <DataTable id="all-ports" exportName="ports" rows={ports.data} rowKey={p => p.id} defaultSort="use" defaultDesc columns={[
            { key: 'device', label: 'Device', nowrap: true, value: p => p.device_name, render: p => <Link to={`/devices/${p.device_id}`}>{p.device_name}</Link> },
            { key: 'port', label: 'Port', fixed: true, nowrap: true, className: 'mono', value: p => p.name || `#${p.if_index}`, render: p => <Link to={`/devices/${p.device_id}/ports/${p.id}`}>{p.name || `#${p.if_index}`}</Link> },
            { key: 'alias', label: 'Description', value: p => p.alias, render: p => <span className="dim">{p.alias || '–'}</span> },
            { key: 'status', label: 'Status', value: p => (!p.admin_up ? 'Disabled' : p.oper_up ? 'Up' : 'Down'), render: p => <PortStatus port={p} /> },
            { key: 'type', label: 'Type', nowrap: true, value: p => portTypeName(p) },
            { key: 'vlan', label: 'VLAN', num: true, nowrap: true, value: p => (p.pvid > 0 ? p.pvid : null), render: p => <><div>{p.pvid > 0 ? p.pvid : '–'}</div>{p.trunk && <div className="dim">Trunk</div>}</> },
            { key: 'speed', label: 'Speed', num: true, nowrap: true, value: p => p.speed_bps, render: p => <><div>{speed(p.speed_bps)}</div>{p.duplex && <div className="dim">{p.duplex}</div>}</> },
            { key: 'in', label: 'In', num: true, nowrap: true, value: p => p.in_bps, render: p => bits(p.in_bps) },
            { key: 'out', label: 'Out', num: true, nowrap: true, value: p => p.out_bps, render: p => bits(p.out_bps) },
            { key: 'use', label: 'Use', num: true, value: p => (p.speed_bps > 0 ? portUse(p) : null), render: p => (p.speed_bps > 0 ? `${portUse(p).toFixed(0)}%` : '–') },
            { key: 'meter', label: 'Use bar', render: p => (p.speed_bps > 0 ? <div style={{ width: 90 }}><Meter percent={portUse(p)} /></div> : null) },
            { key: 'errors', label: 'Errors', num: true, value: p => p.in_errors + p.out_errors, render: p => count(p.in_errors + p.out_errors) },
            { key: 'discards', label: 'Discards', num: true, value: p => p.in_discards + p.out_discards, render: p => count(p.in_discards + p.out_discards) },
          ]} />
        )}
      </section>
    </>
  )
}

// Shows where the text that was searched for sits in a result, so it is plain why it matched.
function Marked({ text, query }: { text: string; query: string }) {
  const at = query ? text.toLowerCase().indexOf(query.toLowerCase()) : -1
  if (at < 0) return <>{text}</>
  return <>{text.slice(0, at)}<mark>{text.slice(at, at + query.length)}</mark>{text.slice(at + query.length)}</>
}

export function Search() {
  const [params] = useSearchParams()
  const query = (params.get('q') ?? '').trim()
  usePageTitle(`Search: ${query}`)
  const results = useQuery({ queryKey: ['search', query], queryFn: () => api.get<SearchResult[]>(`/search?q=${encodeURIComponent(query)}`), enabled: !!query })
  // Results arrive best first within each kind, and kinds in a fixed order.
  const groups: { type: string; rows: SearchResult[] }[] = []
  for (const r of results.data ?? []) {
    const last = groups[groups.length - 1]
    if (last?.type === r.type) last.rows.push(r)
    else groups.push({ type: r.type, rows: [r] })
  }
  const total = results.data?.length ?? 0
  return (
    <>
      <div className="head"><h1>Search<span className="sub">{!query ? 'Type in the box at the top to search.' : results.data ? `${total === 0 ? 'Nothing' : total === 1 ? '1 result' : `${total} results`} for “${query}”` : `Searching for “${query}”`}</span></h1></div>
      {results.isError && <div className="notice" role="alert">{results.error.message}</div>}
      {results.isPending && query && <p role="status">Searching…</p>}
      {results.data && total === 0 && (
        <section className="card search-empty">
          <p>Nothing matches “{query}”.</p>
          <p className="dim">Search looks at device names and addresses, port names and descriptions, VLANs, IP and MAC addresses devices have seen, serial numbers, routing peers, and the address plan. A number such as 712 is matched as a whole number, and a MAC address can be typed with any punctuation.</p>
        </section>
      )}
      {groups.length > 1 && (
        <nav className="search-jump" aria-label="Kinds of result">
          {groups.map(g => <a key={g.type} href={`#found-${g.type.replaceAll(' ', '-')}`}>{searchLabel(g.type)} <small>{g.rows.length}</small></a>)}
        </nav>
      )}
      {groups.map(g => (
        <section className="card search-group" key={g.type} id={`found-${g.type.replaceAll(' ', '-')}`}>
          <h2>{searchLabel(g.type)} <small>{g.rows.length}</small></h2>
          {SEARCH_NOTE[g.type] && <p className="dim search-note">{SEARCH_NOTE[g.type]}</p>}
          <ul className="search-list">
            {g.rows.map((r, i) => (
              <li key={`${r.link}-${r.device_id}-${r.title}-${i}`}>
                <Link to={r.link || `/devices/${r.device_id}`}><Marked text={r.title} query={query} /></Link>
                {r.detail && <span className="dim"><Marked text={r.detail} query={query} /></span>}
              </li>
            ))}
          </ul>
        </section>
      ))}
    </>
  )
}

type Unit = 'minutes' | 'hours' | 'days'
const UNIT_MINUTES: Record<Unit, number> = { minutes: 1, hours: 60, days: 1440 }

// every says how often a scan repeats, in the largest whole unit.
function every(minutes: number): string {
  if (minutes % 1440 === 0) return minutes === 1440 ? 'Every day' : `Every ${minutes / 1440} days`
  if (minutes % 60 === 0) return minutes === 60 ? 'Every hour' : `Every ${minutes / 60} hours`
  return `Every ${minutes} min`
}

function split(minutes: number): [string, Unit] {
  if (minutes % 1440 === 0) return [String(minutes / 1440), 'days']
  if (minutes % 60 === 0) return [String(minutes / 60), 'hours']
  return [String(minutes), 'minutes']
}

// until says when something is next due.
function until(iso: string | null, now: number): string {
  if (!iso) return 'Paused'
  const minutes = Math.round((new Date(iso).getTime() - now) / 60_000)
  if (minutes <= 0) return 'Due now'
  const clock = new Date(iso).toLocaleTimeString(undefined, { hour: '2-digit', minute: '2-digit' })
  if (minutes < 60) return `In ${minutes} min, ${clock}`
  if (minutes < 1440) return `In ${Math.round(minutes / 60)} h, ${clock}`
  return `In ${Math.round(minutes / 1440)} d, ${new Date(iso).toLocaleDateString(undefined, { month: 'short', day: 'numeric' })} ${clock}`
}

// Interval is how often a scan repeats: a number and a unit, between 15 minutes and 7 days.
function Interval({ amount, unit, onAmount, onUnit, label }: { amount: string; unit: Unit; onAmount: (v: string) => void; onUnit: (u: Unit) => void; label: string }) {
  return (
    <span className="repeat-every">
      <input className="input" type="number" min={1} max={unit === 'days' ? 7 : unit === 'hours' ? 168 : 10080} required aria-label={`${label}, amount`} value={amount} onChange={e => onAmount(e.target.value)} />
      <select className="input" aria-label={`${label}, unit`} value={unit} onChange={e => onUnit(e.target.value as Unit)}>
        <option value="minutes">minutes</option>
        <option value="hours">hours</option>
        <option value="days">days</option>
      </select>
    </span>
  )
}

export function Discovery() {
  usePageTitle('Discover devices')
  const queryClient = useQueryClient()
  const [target, setTarget] = useState('')
  const [port, setPort] = useState('161')
  const [interval, setIntervalValue] = useState('60')
  const [communities, setCommunities] = useState('')
  const [repeat, setRepeat] = useState(false)
  const [scanning, setScanning] = useState(false)
  const [amount, setAmount] = useState('1')
  const [unit, setUnit] = useState<Unit>('hours')
  const [error, setError] = useState('')
  const [notice, setNotice] = useState('')
  const [now] = useState(() => Date.now())
  const jobs = useQuery({ queryKey: ['discovery'], queryFn: () => api.get<DiscoveryJob[]>('/discovery'), refetchInterval: query => (query.state.data?.some(j => j.status === 'running') ? 2000 : 15_000) })
  const schedules = useQuery({ queryKey: ['discovery-schedules'], queryFn: () => api.get<DiscoverySchedule[]>('/discovery/schedules'), refetchInterval: 15_000 })
  const refresh = () => {
    queryClient.invalidateQueries({ queryKey: ['discovery'] })
    queryClient.invalidateQueries({ queryKey: ['discovery-schedules'] })
  }
  const body = (scanTarget: string) => ({
    target: scanTarget,
    port: Number(port),
    poll_interval_s: Number(interval),
    credentials: communities.split(/[\s,]+/).filter(Boolean).map(community => ({ version: '2c', community })),
    every_minutes: Number(amount) * UNIT_MINUTES[unit],
  })
  const onDone = {
    onSuccess: () => { setError(''); setScanning(false); setNotice('Scanning. Its progress is under Recent scans, and devices that answer are added.'); refresh() },
    onError: (e: Error) => { setNotice(''); setError(e.message) },
  }
  const scan = useMutation({ mutationFn: () => api.post('/discovery', body(target)), ...onDone })
  const neighbours = useMutation({ mutationFn: () => api.post('/discovery/neighbours', body(target)), ...onDone })
  // A repeating scan is saved, then run at once so its first results don't wait for the scheduler.
  const save = useMutation({
    mutationFn: async (scanTarget: string) => {
      const res = await api.post<{ id: string }>('/discovery/schedules', body(scanTarget))
      await api.post(`/discovery/schedules/${res.id}/run`, {}).catch(() => undefined)
      return scanTarget
    },
    onSuccess: (scanTarget: string) => {
      setError('')
      setNotice(`Saved. ${scanTarget === 'neighbours' ? 'Known neighbours are' : scanTarget + ' is'} being scanned now, then ${every(Number(amount) * UNIT_MINUTES[unit]).toLowerCase()}.`)
      setTarget('')
      setCommunities('')
      setScanning(false)
      refresh()
    },
    onError: (e: Error) => { setNotice(''); setError(e.message) },
  })
  function scanNeighbours() {
    setError('')
    setNotice('')
    if (repeat) save.mutate('neighbours')
    else neighbours.mutate()
  }
  const busy = scan.isPending || neighbours.isPending || save.isPending
  return (
    <>
      <div className="page-head">
        <div>
          <h1>Discover devices</h1>
          <p>Scan a range for devices that answer SNMP and add them. Repeat a scan to pick up new devices as they appear.</p>
        </div>
        <div className="actions">
          <Link className="btn" to="/devices">Back to devices</Link>
          <button type="button" className="btn primary" onClick={() => { setError(''); setNotice(''); setScanning(true) }}><Radar size={15} aria-hidden="true" /> New scan</button>
        </div>
      </div>
      {error && <div className="flash" role="alert">{error}</div>}
      {notice && <div className="discover-saved" role="status" style={{ marginBottom: 12 }}>{notice}</div>}
      <Drawer wide open={scanning} onClose={() => setScanning(false)} onSubmit={() => { setError(''); setNotice(''); if (repeat) save.mutate(target); else scan.mutate() }} title="New scan"
        sub="Devices that answer are added with the community that worked."
        footer={<>
          <button className="btn primary" disabled={busy}>{repeat ? 'Save and scan now' : 'Start scan'}</button>
          <button type="button" className="btn" disabled={busy || !communities} onClick={scanNeighbours}>{repeat ? 'Repeat for known neighbours' : 'Scan known neighbours'}</button>
        </>}>

            <div className="row">
              <label className="field">Address or range <span className="hint">Up to 1,024 addresses, such as 10.0.0.0/24.</span><input className="input" required spellCheck={false} placeholder="10.0.0.0/24" value={target} onChange={e => setTarget(e.target.value)} /></label>
              <label className="field">SNMP port<input className="input" required type="number" min={1} max={65535} value={port} onChange={e => setPort(e.target.value)} /></label>
            </div>
            <div className="row">
              <label className="field">SNMP v2c communities <span className="hint">Tried in order. Separate several with spaces.</span><input className="input" type="password" required autoComplete="off" value={communities} onChange={e => setCommunities(e.target.value)} /></label>
              <label className="field">Poll every (s)<input className="input" required type="number" min={5} max={3600} value={interval} onChange={e => setIntervalValue(e.target.value)} /></label>
            </div>
            <div className="repeat">
              <label className="check"><input type="checkbox" checked={repeat} onChange={e => setRepeat(e.target.checked)} /> Repeat this scan</label>
              {repeat && (
                <>
                  <span className="repeat-label">every</span>
                  <Interval label="Repeat every" amount={amount} unit={unit} onAmount={setAmount} onUnit={setUnit} />
                  <span className="hint">Between 15 minutes and 7 days. Each run adds only devices that aren't monitored yet.</span>
                </>
              )}
            </div>
      </Drawer>
      <div className="grid">
        <section className="s12">
          <h2 className="list-title">Repeating scans</h2>
          {schedules.isError && <p role="alert">Couldn't load repeating scans.</p>}
          {schedules.data && (
            <ul className="slist" aria-label="Repeating scans">
              {schedules.data.length === 0 && <li className="slist-empty">None. Start a new scan and tick Repeat this scan to look for new devices on a schedule.</li>}
              {schedules.data.map(sc => <ScheduleRow key={sc.id} schedule={sc} now={now} onChange={refresh} onError={setError} />)}
            </ul>
          )}
        </section>
        <Card className="s12" title="Recent scans">
          {jobs.data?.length === 0 && <p className="dim">No scans yet.</p>}
          {!!jobs.data?.length && (
            <div className="tbl">
              <table>
                <thead><tr><th>Target</th><th>Status</th><th>Progress</th><th className="num">Answered</th><th className="num">Added</th><th className="num">Started</th></tr></thead>
                <tbody>
                  {jobs.data.map(j => (
                    <tr key={j.id}>
                      <td className="mono nw">{j.target}{j.scheduled && <span className="chip repeat-chip">Repeating</span>}</td>
                      <td>{j.status === 'running' ? <Status kind="warning">Scanning</Status> : j.status === 'done' ? <Status kind="good">Finished</Status> : <span title={j.error}><Status kind="serious">Stopped</Status></span>}</td>
                      <td><div className="progress" role="img" aria-label={`${j.scanned} of ${j.total} addresses`}><span style={{ width: `${j.total ? ((j.status === 'done' ? j.total : j.scanned) / j.total) * 100 : 0}%` }} /></div></td>
                      <td className="num">{count(j.found)}</td>
                      <td className="num">{count(j.added)}</td>
                      <td className="num nw">{ago(j.started_at)}</td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          )}
        </Card>
      </div>
    </>
  )
}

function ScheduleRow({ schedule: sc, now, onChange, onError }: { schedule: DiscoverySchedule; now: number; onChange: () => void; onError: (m: string) => void }) {
  const [open, setOpen] = useState(false)
  const [amount, setAmount] = useState(() => split(sc.every_minutes)[0])
  const [unit, setUnit] = useState<Unit>(() => split(sc.every_minutes)[1])
  const [deleting, setDeleting] = useState(false)
  const update = useMutation({
    mutationFn: (change: { every_minutes: number; enabled: boolean }) => api.put(`/discovery/schedules/${sc.id}`, change),
    onSuccess: () => { setOpen(false); onError(''); onChange() },
    onError: (e: Error) => onError(e.message),
  })
  // Asked to run, and not yet seen running: the scan starts on the server a moment later.
  const [asked, setAsked] = useState<{ was: string | null; at: number } | undefined>(undefined)
  const run = useMutation({
    mutationFn: () => api.post(`/discovery/schedules/${sc.id}/run`, {}),
    onMutate: () => setAsked({ was: sc.last_run_at ?? null, at: Date.now() }),
    onSuccess: () => { onError(''); onChange(); window.dispatchEvent(new CustomEvent('nocone:toast', { detail: 'Scan started. Its progress is under Recent scans.' })) },
    onError: (e: Error) => { setAsked(undefined); onError(e.message) },
  })
  const waiting = asked !== undefined
  useEffect(() => {
    if (!waiting) return
    if (!asked || sc.last_status === 'running' || (sc.last_run_at ?? null) !== asked.was) { setAsked(undefined); return }
    const tick = setInterval(onChange, 2000)
    const stop = setTimeout(() => setAsked(undefined), Math.max(0, asked.at + 60_000 - Date.now()))
    return () => { clearInterval(tick); clearTimeout(stop) }
  }, [waiting, asked, sc.last_status, sc.last_run_at, onChange])
  const remove = useMutation({ mutationFn: () => api.delete(`/discovery/schedules/${sc.id}`), onSuccess: () => { setDeleting(false); setOpen(false); onChange() }, onError: (e: Error) => { setDeleting(false); onError(e.message) } })
  const name = sc.target === 'neighbours' ? 'Known neighbours' : sc.target
  const running = sc.last_status === 'running'
  return (
    <li className={sc.enabled ? 'slist-row' : 'slist-row off'} onClick={() => setOpen(true)}>
      <div><span className="slist-name mono">{name}</span><span className="slist-sub">{every(sc.every_minutes)}{sc.added_total > 0 && `, ${count(sc.added_total)} added in all`}</span></div>
      <div className="slist-facts">{running ? 'Scanning now' : !sc.last_run_at ? 'Not run yet' : `Last ${ago(sc.last_run_at)}: ${count(sc.last_found)} answered, ${count(sc.last_added)} new`}</div>
      <div className="slist-flags">{!sc.enabled && <span className="flag off">Paused</span>}{running && <span className="flag good">Scanning</span>}</div>
      <div className="slist-side" onClick={e => e.stopPropagation()}>
        <span className="slist-when" title="Next run">{sc.enabled ? until(sc.next_run_at, now) : ''}</span>
        <button type="button" className="btn small" disabled={run.isPending || running || waiting} aria-busy={running || waiting} onClick={() => run.mutate()}>{waiting ? 'Starting…' : running ? 'Scanning…' : 'Run now'}</button>
        <button type="button" className="btn small" onClick={() => setOpen(true)}>Edit</button>
      </div>
      <div onClick={e => e.stopPropagation()}>
        <Drawer open={open} onClose={() => setOpen(false)} title={name} sub={sc.created_by ? `Saved by ${sc.created_by}` : undefined}
          onSubmit={() => update.mutate({ every_minutes: Number(amount) * UNIT_MINUTES[unit], enabled: sc.enabled })}
          footer={<><button className="btn primary" disabled={update.isPending}>Save changes</button><button type="button" className="btn" onClick={() => setOpen(false)}>Cancel</button></>}>
          <div className="field">Repeat every<Interval label={`Repeat ${name} every`} amount={amount} unit={unit} onAmount={setAmount} onUnit={setUnit} /><span className="hint">Between 15 minutes and 7 days.</span></div>
          <dl className="field-list">
            <div><dt>Last run</dt><dd>{sc.last_run_at ? `${ago(sc.last_run_at)}, ${count(sc.last_found)} answered, ${count(sc.last_added)} new` : 'Not yet'}</dd></div>
            <div><dt>Next run</dt><dd>{sc.enabled ? until(sc.next_run_at, now) : 'Paused'}</dd></div>
            <div><dt>Added in all</dt><dd>{count(sc.added_total)} devices</dd></div>
          </dl>
          <DrawerDanger>
            <button type="button" className="btn" disabled={update.isPending} onClick={() => update.mutate({ every_minutes: sc.every_minutes, enabled: !sc.enabled })}>{sc.enabled ? 'Pause' : 'Resume'}</button>
            <button type="button" className="btn danger" onClick={() => setDeleting(true)}>Stop repeating</button>
          </DrawerDanger>
        </Drawer>
        <Confirm open={deleting} title={`Stop scanning ${name}?`} body="The scan stops repeating. Devices it added stay monitored, and its past runs stay in Recent scans." confirm="Stop repeating" busy={remove.isPending} onConfirm={() => remove.mutate()} onCancel={() => setDeleting(false)} />
      </div>
    </li>
  )
}

export function Profiles({ canWrite = false }: { canWrite?: boolean }) {
  usePageTitle('Device support')
  const profiles = useQuery({ queryKey: ['profiles'], queryFn: () => api.get<ProfileInfo[]>('/profiles') })
  return (
    <>
      <div className="head"><h1>Device support<span className="sub">Device families {brandName()} recognises. Anything else still works through standard MIBs. MikroTik has been checked on a real CCR2116. The others are written from published MIBs and haven't met real hardware yet.</span></h1></div>
      <UnsupportedDevices canWrite={canWrite} />
      <section className="card">
        {profiles.isError && <div className="notice" role="alert">{profiles.error.message}</div>}
        {!!profiles.data?.length && (
          <div className="tbl">
            <table>
              <thead><tr><th>Family</th><th>Vendor</th><th>Type</th><th className="num">Data sets</th><th>Based on</th></tr></thead>
              <tbody>
                {profiles.data.map(p => <tr key={p.id}><td className="nw"><strong>{p.name}</strong></td><td className="dim nw"><span className="vendor-cell"><VendorLogo identity={{ vendor: p.vendor, profile_id: p.id }} size={16} withInitial />{p.vendor || '–'}</span></td><td className="dim">{p.type || '–'}</td><td className="num">{p.items}</td><td className="dim">{p.provenance.join(', ')}</td></tr>)}
              </tbody>
            </table>
          </div>
        )}
      </section>
    </>
  )
}
