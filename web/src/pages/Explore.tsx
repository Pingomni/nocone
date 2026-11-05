import { VendorLogo } from '../components/VendorLogo'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { useState, type FormEvent } from 'react'
import { Link, useSearchParams } from 'react-router-dom'
import { DataTable } from '../components/DataTable'
import { Card, Meter, PortStatus, Status, usePageTitle } from '../components/ui'
import { api } from '../lib/api'
import { ago, bits, count, speed } from '../lib/format'
import { portTypeName } from '../lib/ports'
import type { DiscoveryJob, Port, ProfileInfo, SearchResult } from '../lib/types'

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

export function Search() {
  const [params] = useSearchParams()
  const query = params.get('q') ?? ''
  usePageTitle(`Search: ${query}`)
  const results = useQuery({ queryKey: ['search', query], queryFn: () => api.get<SearchResult[]>(`/search?q=${encodeURIComponent(query)}`), enabled: !!query })
  return (
    <>
      <div className="head"><h1>Search<span className="sub">Results for “{query}”</span></h1></div>
      <section className="card">
        {results.isPending && query && <p role="status">Searching…</p>}
        {results.isError && <div className="notice" role="alert">{results.error.message}</div>}
        {results.data?.length === 0 && <p className="dim">Nothing matches. You can search device names, addresses, port names and descriptions, MAC addresses and more.</p>}
        {!!results.data?.length && (
          <div className="tbl">
            <table>
              <thead><tr><th>Type</th><th>Match</th><th>Where</th></tr></thead>
              <tbody>
                {results.data.map((r, i) => (
                  <tr key={`${r.device_id}-${i}`}>
                    <td className="dim nw">{r.type.charAt(0).toUpperCase() + r.type.slice(1)}</td>
                    <td><Link to={r.link || `/devices/${r.device_id}`}>{r.title}</Link></td>
                    <td className="dim">{r.detail}</td>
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

export function Discovery() {
  usePageTitle('Discover devices')
  const queryClient = useQueryClient()
  const [target, setTarget] = useState('')
  const [port, setPort] = useState('161')
  const [interval, setIntervalValue] = useState('60')
  const [communities, setCommunities] = useState('')
  const [error, setError] = useState('')
  const jobs = useQuery({ queryKey: ['discovery'], queryFn: () => api.get<DiscoveryJob[]>('/discovery'), refetchInterval: query => (query.state.data?.some(j => j.status === 'running') ? 2000 : 15_000) })
  const body = () => ({
    target,
    port: Number(port),
    poll_interval_s: Number(interval),
    credentials: communities.split(/[\s,]+/).filter(Boolean).map(community => ({ version: '2c', community })),
  })
  const onDone = {
    onSuccess: () => { setError(''); queryClient.invalidateQueries({ queryKey: ['discovery'] }) },
    onError: (e: Error) => setError(e.message),
  }
  const scan = useMutation({ mutationFn: () => api.post('/discovery', body()), ...onDone })
  const neighbours = useMutation({ mutationFn: () => api.post('/discovery/neighbours', body()), ...onDone })
  function submit(event: FormEvent) {
    event.preventDefault()
    setError('')
    scan.mutate()
  }
  return (
    <>
      <div className="head"><h1>Discover devices<span className="sub">Scan a range for devices that answer SNMP, and add them automatically.</span></h1><Link className="btn" to="/devices">Back to devices</Link></div>
      <div className="grid">
        <Card className="s12" title="New scan">
          <form className="form" onSubmit={submit}>
            {error && <div className="flash" role="alert">{error}</div>}
            <div className="row">
              <label className="field">Address or range <span className="hint">Up to 1,024 addresses, such as 10.0.0.0/24.</span><input className="input" required spellCheck={false} placeholder="10.0.0.0/24" value={target} onChange={e => setTarget(e.target.value)} /></label>
              <label className="field">SNMP port<input className="input" required type="number" min={1} max={65535} value={port} onChange={e => setPort(e.target.value)} /></label>
            </div>
            <div className="row">
              <label className="field">SNMP v2c communities <span className="hint">Tried in order. Separate several with spaces.</span><input className="input" type="password" required autoComplete="off" value={communities} onChange={e => setCommunities(e.target.value)} /></label>
              <label className="field">Poll every (s)<input className="input" required type="number" min={5} max={3600} value={interval} onChange={e => setIntervalValue(e.target.value)} /></label>
            </div>
            <div className="form-actions">
              <button className="btn primary" disabled={scan.isPending}>Start scan</button>
              <button type="button" className="btn" disabled={neighbours.isPending || !communities} onClick={() => { setError(''); neighbours.mutate() }}>Scan known neighbours instead</button>
            </div>
          </form>
        </Card>
        <Card className="s12" title="Recent scans">
          {jobs.data?.length === 0 && <p className="dim">No scans yet.</p>}
          {!!jobs.data?.length && (
            <div className="tbl">
              <table>
                <thead><tr><th>Target</th><th>Status</th><th>Progress</th><th className="num">Answered</th><th className="num">Added</th><th className="num">Started</th></tr></thead>
                <tbody>
                  {jobs.data.map(j => (
                    <tr key={j.id}>
                      <td className="mono nw">{j.target}</td>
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

export function Profiles() {
  usePageTitle('Device support')
  const profiles = useQuery({ queryKey: ['profiles'], queryFn: () => api.get<ProfileInfo[]>('/profiles') })
  return (
    <>
      <div className="head"><h1>Device support<span className="sub">Device families NOCOne recognises. Anything else still works through standard MIBs. MikroTik has been checked on a real CCR2116. The others are written from published MIBs and haven't met real hardware yet.</span></h1></div>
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
