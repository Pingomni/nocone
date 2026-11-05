import { RoleTile, type PortRole } from '../components/Live'
import { lazy, Suspense, useEffect, useState, type ReactNode } from 'react'
import { Link, useNavigate } from 'react-router-dom'
import type { Range } from '../charts/RangeSelect'
import { UPlotChart } from '../charts/UPlotChart'
import { AlertsRaisedBody, AlertsRaisedHistoryLink } from '../components/AlertsRaised'
import { PortHeatmap } from '../components/PortHeatmap'
import { TopTalkers } from '../components/TopTalkers'
import { DeviceStatus, Status } from '../components/ui'
import { EVENT_STATUS } from '../device/ReadingLimits'
import { valueText } from '../device/health'
import { agoShort, bits, count, duration } from '../lib/format'
import { dataSize, packetRate } from '../lib/ports'
import type { Alert, Bill, Device, Entity, FleetEntity, Overview, Port, RangeResult, ServiceCheck } from '../lib/types'
import { AlertTable } from '../pages/Alerts'
import { entityIcon } from '../pages/AlertCheckers'
import { useLive } from './live'
import { AlertsTile, AttentionModule, BusiestPorts, DevicesDown, DevicesTile, HealthBanner, LiveNetwork, NetworkSummary, PortsTile, RecentChanges, TrafficSummary, TrafficTile } from './overviewModules'
import { DEVICE_GRAPHS, DEVICE_RANKINGS, PORT_GRAPHS, PORT_RANKINGS, STAT_METRICS } from './catalog'

const NetworkMap = lazy(() => import('../pages/NetworkMap').then(m => ({ default: m.MapView })))

type Config = Record<string, string>
const number = (text: string | undefined, fallback: number) => {
  const n = Number(text)
  return Number.isFinite(n) && n > 0 ? Math.min(n, 100) : fallback
}
const COLORS2 = ['--series-1', '--series-2']
const COLORS4 = ['--series-1', '--series-2', '--series-3', '--series-4']

function Empty({ children }: { children: ReactNode }) {
  return <p className="dim widget-empty">{children}</p>
}

function Problem({ error }: { error: Error }) {
  return <div className="notice" role="alert">{error.message}</div>
}

function useTick(ms: number) {
  const [, setTick] = useState(0)
  useEffect(() => {
    const timer = window.setInterval(() => setTick(t => t + 1), ms)
    return () => window.clearInterval(timer)
  }, [ms])
}

function Status_() {
  const overview = useLive<Overview>(['overview'], '/overview')
  const alerts = useLive<Alert[]>(['alerts'], '/alerts')
  if (overview.isError) return <Problem error={overview.error} />
  const o = overview.data
  if (!o) return null
  const firing = alerts.data ?? []
  const critical = firing.filter(a => a.severity === 'critical').length
  const box = (label: string, value: ReactNode, detail: ReactNode, bad?: boolean, to?: string) => (
    <Link className={`stat-box${bad ? ' bad' : ''}`} to={to ?? '/'}>
      <span className="stat-label">{label}</span><span className="stat-value">{value}</span><span className="stat-detail">{detail}</span>
    </Link>
  )
  return (
    <div className="stat-row">
      {box('Devices up', `${count(o.devices_up)} / ${count(o.devices_total)}`, o.devices_down ? `${count(o.devices_down)} down` : 'None down', o.devices_down > 0, '/devices')}
      {box('Ports up', o.ports_total ? `${((o.ports_up / o.ports_total) * 100).toFixed(1)}%` : '–', `${count(o.ports_up)} of ${count(o.ports_total)}`, false, '/ports')}
      {box('Active alerts', count(firing.length), `${count(critical)} critical`, critical > 0, '/alerts')}
      {box('Traffic in', bits(o.in_bps), 'All ports', false, '/ports')}
      {box('Traffic out', bits(o.out_bps), 'All ports', false, '/ports')}
    </div>
  )
}

function Stat({ config }: { config: Config }) {
  const metric = config.metric || 'devices_down'
  const overview = useLive<Overview>(['overview'], '/overview')
  const alerts = useLive<Alert[]>(['alerts'], '/alerts', metric === 'alerts' || metric === 'critical')
  if (overview.isError) return <Problem error={overview.error} />
  const o = overview.data
  if (!o) return null
  const list = alerts.data ?? []
  const values: Record<string, string> = {
    devices_up: count(o.devices_up), devices_down: count(o.devices_down), ports_up: count(o.ports_up), ports_down: count(o.ports_down),
    alerts: count(list.length), critical: count(list.filter(a => a.severity === 'critical').length), in_bps: bits(o.in_bps), out_bps: bits(o.out_bps),
  }
  const bad = (metric === 'devices_down' && o.devices_down > 0) || (metric === 'critical' && list.some(a => a.severity === 'critical')) || (metric === 'alerts' && list.length > 0)
  return <div className={`big-number${bad ? ' bad' : ''}`}><span>{values[metric]}</span><small>{STAT_METRICS.find(([k]) => k === metric)?.[1]}</small></div>
}

function Devices({ config }: { config: Config }) {
  const devices = useLive<Device[]>(['devices'], '/devices?limit=5000')
  if (devices.isError) return <Problem error={devices.error} />
  const problems = (d: Device) => d.status !== 'up' || d.ports_down > 0
  const list = (devices.data ?? []).filter(d => config.status !== 'problems' || problems(d)).slice(0, number(config.n, 50))
  if (devices.data && !list.length) return <Empty>{config.status === 'problems' ? 'Every device is fine.' : 'No devices yet.'}</Empty>
  return (
    <div className="tbl"><table>
      <thead><tr><th>Device</th><th>Status</th><th className="num">Processor</th><th className="num">Ports down</th><th className="num">Latency</th></tr></thead>
      <tbody>{list.map(d => (
        <tr key={d.id} className="row-link">
          <td className="nw"><Link to={`/devices/${d.id}`}>{d.display_name || d.sys_name || d.host}</Link></td>
          <td><DeviceStatus device={d} /></td>
          <td className="num">{d.cpu_percent == null ? '–' : `${Math.round(d.cpu_percent)}%`}</td>
          <td className="num">{count(d.ports_down)}</td>
          <td className="num nw">{d.latency_ms == null ? '–' : `${d.latency_ms.toFixed(1)} ms`}</td>
        </tr>
      ))}</tbody>
    </table></div>
  )
}

function Sensors({ config }: { config: Config }) {
  const sensors = useLive<FleetEntity[]>(['fleet', 'sensor'], '/entities?kind=sensor&limit=2000')
  if (sensors.isError) return <Problem error={sensors.error} />
  const rank: Record<string, number> = { alert: 0, warning: 1, ok: 2, ignore: 3 }
  const list = (sensors.data ?? [])
    .filter(e => config.show === 'all' || e.event === 'alert' || e.event === 'warning')
    .filter(e => !config.class || e.class === config.class)
    .sort((a, b) => (rank[a.event] ?? 9) - (rank[b.event] ?? 9) || a.device_name.localeCompare(b.device_name) || a.name.localeCompare(b.name))
    .slice(0, number(config.n, 50))
  if (sensors.data && !list.length) return <Empty>{config.show === 'all' ? 'No sensors found.' : 'Every sensor is within its limits.'}</Empty>
  return (
    <div className="tbl"><table>
      <thead><tr><th>Device</th><th>Sensor</th><th>Status</th><th className="num">Value</th></tr></thead>
      <tbody>{list.map(e => {
        const status = EVENT_STATUS[e.event]
        return (
          <tr key={e.id}>
            <td className="nw"><Link to={`/devices/${e.device_id}?tab=health&sub=sensors`}>{e.device_name}</Link></td>
            <td>{e.name}</td>
            <td>{status && <Status kind={status.kind}>{status.label}</Status>}</td>
            <td className="num nw">{e.value == null ? '–' : valueText(e.value, e.unit)}</td>
          </tr>
        )
      })}</tbody>
    </table></div>
  )
}

function Checks({ config }: { config: Config }) {
  const checks = useLive<ServiceCheck[]>(['checks'], '/checks')
  if (checks.isError) return <Problem error={checks.error} />
  const list = (checks.data ?? []).filter(c => config.show !== 'failed' || c.status === 'failed').sort((a, b) => Number(b.status === 'failed') - Number(a.status === 'failed'))
  if (checks.data && !list.length) return <Empty>{config.show === 'failed' ? 'All service checks are passing.' : 'No service checks yet.'}</Empty>
  return (
    <div className="tbl"><table>
      <thead><tr><th>Check</th><th>Status</th><th>Detail</th><th className="num">Response</th></tr></thead>
      <tbody>{list.map(c => (
        <tr key={c.id}>
          <td className="nw"><strong>{c.name}</strong></td>
          <td>{c.status === 'ok' ? <Status kind="good">OK</Status> : c.status === 'failed' ? <Status kind="critical">Failed</Status> : <Status kind="off">Waiting</Status>}</td>
          <td className="dim">{c.detail || '–'}</td>
          <td className="num nw">{c.latency_ms == null ? '–' : `${c.latency_ms.toFixed(0)} ms`}</td>
        </tr>
      ))}</tbody>
    </table></div>
  )
}

function Bills({ config }: { config: Config }) {
  const bills = useLive<Bill[]>(['bills'], '/bills')
  if (bills.isError) return <Problem error={bills.error} />
  const list = [...(bills.data ?? [])].sort((a, b) => b.used_percent - a.used_percent).slice(0, number(config.n, 20))
  if (bills.data && !list.length) return <Empty>No bills yet.</Empty>
  return (
    <div className="bars">
      {list.map(b => {
        const used = b.kind === 'cdr' ? bits(b.usage.rate_95_bps) : dataSize(b.usage.in_bytes + b.usage.out_bytes)
        const allowed = b.kind === 'cdr' ? bits(b.commit_bps) : dataSize(b.quota_bytes)
        return (
          <div className="bar-row" key={b.id}>
            <Link to={`/bills/${b.id}`}>{b.name}</Link>
            <div className="bar-track"><div className={`bar-fill${b.used_percent > 100 ? ' over' : ''}`} style={{ width: `${Math.min(100, b.used_percent)}%` }} /></div>
            <span className="num nw">{used} of {allowed}</span>
          </div>
        )
      })}
    </div>
  )
}

function Traffic({ range, config }: { range: Range; config: Config }) {
  const traffic = useLive<RangeResult>(['overview-traffic', range], `/overview/traffic?range=${range}`)
  if (traffic.isError) return <Problem error={traffic.error} />
  return <div className="fill-chart"><UPlotChart data={traffic.data} colors={COLORS2} fmt={bits} mirror={config.style !== 'area'} area={config.style === 'area'} label={config.title || 'Network traffic'} history={{ src: '/overview/traffic', mirror: true }} /></div>
}

const percent = (v: number) => `${v.toFixed(v >= 10 || v === 0 ? 0 : 1)}%`
const perSecond = (v: number) => `${v.toFixed(v >= 10 || v === 0 ? 0 : 2)}/s`

function DeviceGraph({ config, range }: { config: Config; range: Range }) {
  const kind = config.kind || 'traffic'
  const graph = useLive<RangeResult>(['widget-device', config.device, kind, range], `/devices/${config.device}/metrics?kind=${kind}&range=${range}`, !!config.device)
  if (!config.device) return <Empty>Choose a device in this widget's settings.</Empty>
  if (graph.isError) return <Problem error={graph.error} />
  const label = DEVICE_GRAPHS.find(([k]) => k === kind)?.[1] ?? kind
  if (kind === 'traffic') return <div className="fill-chart"><UPlotChart data={graph.data} colors={COLORS2} fmt={bits} mirror label={label} history={{ src: `/devices/${config.device}/metrics?kind=${kind}`, mirror: true }} /></div>
  const fmt = kind === 'cpu' || kind === 'availability' ? percent : kind === 'latency' ? (v: number) => `${v.toFixed(1)} ms` : kind === 'uptime' ? (v: number) => duration(v * 86400) : (v: number) => `${v.toFixed(2)} s`
  return <div className="fill-chart"><UPlotChart data={graph.data} colors={COLORS2} fmt={fmt} yMax={kind === 'cpu' || kind === 'availability' ? 100 : undefined} area label={label} history={{ src: `/devices/${config.device}/metrics?kind=${kind}`, area: true, yMax: kind === 'cpu' || kind === 'availability' ? 100 : undefined }} /></div>
}

function PortGraph({ config, range }: { config: Config; range: Range }) {
  const kind = config.kind || 'traffic'
  const graph = useLive<RangeResult>(['widget-port', config.port, kind, range], `/devices/${config.device}/metrics?kind=${kind}&port=${config.port}&range=${range}`, !!config.device && !!config.port)
  if (!config.device || !config.port) return <Empty>Choose a device and port in this widget's settings.</Empty>
  if (graph.isError) return <Problem error={graph.error} />
  const label = PORT_GRAPHS.find(([k]) => k === kind)?.[1] ?? kind
  const fmt = kind === 'traffic' || kind === 'ipv6' ? bits : kind === 'unicast' || kind === 'nonunicast' ? packetRate : kind === 'percent' ? percent : kind === 'pktsize' ? (v: number) => `${Math.round(v)} B` : perSecond
  return <div className="fill-chart"><UPlotChart data={graph.data} colors={COLORS4} fmt={fmt} mirror label={label} emptyText="Nothing recorded in this period." history={{ src: `/devices/${config.device}/metrics?kind=${kind}&port=${config.port}`, mirror: true }} /></div>
}

function Reading({ config, range }: { config: Config; range: Range }) {
  const entities = useLive<Entity[]>(['device-entities', config.device], `/devices/${config.device}/entities`, !!config.device)
  const graph = useLive<RangeResult>(['widget-reading', config.sensor, range], `/devices/${config.device}/metrics?kind=entities&ids=${config.sensor}&range=${range}`, !!config.device && !!config.sensor)
  if (!config.device || !config.sensor) return <Empty>Choose a device and reading in this widget's settings.</Empty>
  if (entities.isError) return <Problem error={entities.error} />
  const e = entities.data?.find(x => x.id === config.sensor)
  if (entities.data && !e) return <Empty>That reading is no longer reported.</Empty>
  if (!e) return null
  const status = EVENT_STATUS[e.event]
  return (
    <div className="reading">
      <div className={`big-number small${e.event === 'alert' ? ' bad' : e.event === 'warning' ? ' warn' : ''}`}><span>{e.value == null ? '–' : valueText(e.value, e.unit)}</span><small>{e.name}</small></div>
      {status && <div className="reading-status"><Status kind={status.kind}>{status.label}</Status></div>}
      <div className="reading-chart"><UPlotChart data={graph.data} colors={COLORS2} fmt={v => valueText(v, e.unit)} fit bare label={e.name} history={{ src: `/devices/${config.device}/metrics?kind=entities&ids=${config.sensor}`, unit: 'value', suffix: e.unit, fit: true }} /></div>
    </div>
  )
}

function Heatmap({ config }: { config: Config }) {
  const navigate = useNavigate()
  const ports = useLive<Port[]>(['device-ports', config.device], `/devices/${config.device}/ports`, !!config.device)
  if (!config.device) return <Empty>Choose a device in this widget's settings.</Empty>
  if (ports.isError) return <Problem error={ports.error} />
  return <PortHeatmap ports={ports.data ?? []} onSelect={id => navigate(`/devices/${config.device}/ports/${id}`)} />
}

function TopPorts({ config }: { config: Config }) {
  const metric = config.metric || 'use'
  const kind = config.kind === undefined ? 'physical' : config.kind
  const ports = useLive<(Port & { device_name: string })[]>(['ports-all', kind], `/ports?kind=${kind}&limit=5000`)
  if (ports.isError) return <Problem error={ports.error} />
  const score = (p: Port) => {
    if (metric === 'in') return p.in_bps
    if (metric === 'out') return p.out_bps
    if (metric === 'errors') return p.in_errors + p.out_errors
    if (metric === 'discards') return p.in_discards + p.out_discards
    return p.speed_bps > 0 ? (Math.max(p.in_bps, p.out_bps) / p.speed_bps) * 100 : 0
  }
  const list = [...(ports.data ?? [])].filter(p => score(p) > 0).sort((a, b) => score(b) - score(a)).slice(0, number(config.n, 10))
  if (ports.data && !list.length) return <Empty>{metric === 'errors' || metric === 'discards' ? `No ports have ${metric}.` : 'No traffic yet.'}</Empty>
  const top = list.length ? score(list[0]) : 1
  const text = (p: Port) => (metric === 'use' ? percent(score(p)) : metric === 'errors' || metric === 'discards' ? count(score(p)) : bits(score(p)))
  return (
    <div className="bars" aria-label={`Ports by ${PORT_RANKINGS.find(([k]) => k === metric)?.[1]}`}>
      {list.map(p => (
        <div className="bar-row" key={p.id}>
          <Link to={`/devices/${p.device_id}/ports/${p.id}`} title={p.alias || undefined}>{p.device_name} {p.name}</Link>
          <div className="bar-track"><div className="bar-fill" style={{ width: `${metric === 'use' ? Math.min(100, score(p)) : (score(p) / top) * 100}%` }} /></div>
          <span className="num nw">{text(p)}</span>
        </div>
      ))}
    </div>
  )
}

function TopDevices({ config }: { config: Config }) {
  const metric = config.metric || 'cpu'
  const devices = useLive<Device[]>(['devices'], '/devices?limit=5000')
  if (devices.isError) return <Problem error={devices.error} />
  const score = (d: Device) => (metric === 'latency' ? d.latency_ms ?? 0 : metric === 'poll' ? d.last_poll_ms ?? 0 : metric === 'ports_down' ? d.ports_down : d.cpu_percent ?? 0)
  const text = (d: Device) => (metric === 'latency' ? `${score(d).toFixed(1)} ms` : metric === 'poll' ? `${(score(d) / 1000).toFixed(2)} s` : metric === 'ports_down' ? count(score(d)) : percent(score(d)))
  const list = [...(devices.data ?? [])].filter(d => score(d) > 0).sort((a, b) => score(b) - score(a)).slice(0, number(config.n, 10))
  if (devices.data && !list.length) return <Empty>Nothing to rank yet.</Empty>
  const top = metric === 'cpu' ? 100 : list.length ? score(list[0]) : 1
  return (
    <div className="bars" aria-label={`Devices by ${DEVICE_RANKINGS.find(([k]) => k === metric)?.[1]}`}>
      {list.map(d => (
        <div className="bar-row" key={d.id}>
          <Link to={`/devices/${d.id}`}>{d.display_name || d.sys_name || d.host}</Link>
          <div className="bar-track"><div className="bar-fill" style={{ width: `${(score(d) / top) * 100}%` }} /></div>
          <span className="num nw">{text(d)}</span>
        </div>
      ))}
    </div>
  )
}

const SEVERITY_RANK: Record<string, number> = { warning: 1, serious: 2, critical: 3 }

function Alerts({ config }: { config: Config }) {
  const alerts = useLive<Alert[]>(['alerts-open'], '/alerts?open=1')
  if (alerts.isError) return <Problem error={alerts.error} />
  const list = (alerts.data ?? []).filter(a => a.state === 'firing' && SEVERITY_RANK[a.severity] >= (SEVERITY_RANK[config.severity] ?? 0))
  if (alerts.data && !list.length) return <Empty>Nothing needs attention.</Empty>
  return <AlertTable alerts={list} canAck={false} />
}

function AlertBoxes({ config }: { config: Config }) {
  const alerts = useLive<Alert[]>(['alerts-open'], '/alerts?open=1')
  if (alerts.isError) return <Problem error={alerts.error} />
  const list = (alerts.data ?? []).filter(a => a.state === 'firing' && SEVERITY_RANK[a.severity] >= (SEVERITY_RANK[config.severity] ?? 0))
  if (alerts.data && !list.length) return <div className="all-clear">All clear</div>
  return (
    <div className="alert-boxes">
      {list.map(a => {
        const Icon = entityIcon(a.entity_type)
        return (
          <Link key={a.id} className={`alert-box ${a.severity}`} to={a.device_id ? `/devices/${a.device_id}` : '/alerts'}>
            <strong><Icon size={14} aria-hidden="true" /> {a.device_name}</strong>
            <span>{a.entity_name || a.rule_name}</span>
            <small>{a.rule_name}, {agoShort(a.fired_at ?? a.started_at)}</small>
          </Link>
        )
      })}
    </div>
  )
}

interface LogLine { id: string | number; device_id?: string; device_name?: string; message: string; at?: string; started_at?: string; app?: string; severity?: string | number }

function Log({ kind, config }: { kind: 'events' | 'syslog' | 'alerts'; config: Config }) {
  const limit = number(config.n, 30)
  const q = config.q ?? ''
  const logs = useLive<{ items: LogLine[] }>(['widget-log', kind, q, limit], `/logs/${kind}?limit=${limit}&offset=0${q ? `&q=${encodeURIComponent(q)}` : ''}`)
  if (logs.isError) return <Problem error={logs.error} />
  if (logs.data && !logs.data.items.length) return <Empty>{q ? 'Nothing matches.' : 'Nothing yet.'}</Empty>
  return (
    <ul className="log-feed">
      {logs.data?.items.map(line => {
        const at = line.at ?? line.started_at
        return (
          <li key={line.id}>
            <time className="dim nw" title={at ? new Date(at).toLocaleString() : undefined}>{at ? agoShort(at) : ''}</time>
            {line.device_id ? <Link className="nw" to={`/devices/${line.device_id}`}>{line.device_name}</Link> : <span className="nw">{line.device_name}</span>}
            <span className="log-message">{line.app && <b>{line.app} </b>}{line.message}</span>
          </li>
        )
      })}
    </ul>
  )
}

function ClockWidget({ config }: { config: Config }) {
  useTick(1000)
  const now = new Date()
  const zone = config.zone === 'UTC' ? 'UTC' : undefined
  return (
    <div className="big-number clock">
      <span>{now.toLocaleTimeString(undefined, { hour: '2-digit', minute: '2-digit', second: '2-digit', hour12: false, timeZone: zone })}</span>
      <small>{now.toLocaleDateString(undefined, { weekday: 'long', month: 'long', day: 'numeric', timeZone: zone })}{zone ? ', UTC' : ''}</small>
    </div>
  )
}

interface TopologyData { nodes: { id: string; label: string }[]; links: { source: string; target: string; source_port?: string; target_port?: string; bps: number; use_percent: number }[] }

function Links({ config }: { config: Config }) {
  const topology = useLive<TopologyData>(['topology'], '/topology')
  if (topology.isError) return <Problem error={topology.error} />
  const label = (id: string) => topology.data?.nodes.find(n => n.id === id)?.label ?? id
  const list = [...(topology.data?.links ?? [])].sort((a, b) => b.use_percent - a.use_percent).slice(0, number(config.n, 10))
  if (topology.data && !list.length) return <Empty>No links found yet. They come from LLDP and CDP.</Empty>
  return (
    <div className="bars">
      {list.map(l => (
        <div className="bar-row" key={`${l.source}|${l.target}`}>
          <span className="name">{label(l.source)} to {label(l.target)}</span>
          <div className="bar-track"><div className="bar-fill" style={{ width: `${Math.min(100, l.use_percent)}%` }} /></div>
          <span className="num nw">{percent(l.use_percent)}</span>
        </div>
      ))}
    </div>
  )
}

function AlertHistory() {
  const [table, setTable] = useState(false)
  return (
    <div className="fill-chart">
      <span className="widget-corner"><AlertsRaisedHistoryLink /><button type="button" className="btn small" aria-pressed={table} onClick={() => setTable(!table)}>{table ? 'Chart' : 'Table'}</button></span>
      <AlertsRaisedBody showTable={table} />
    </div>
  )
}

function RoleWidget({ role, range }: { role: PortRole; range: string }) {
  const overview = useLive<Overview>(['overview'], '/overview')
  if (overview.isError) return <Problem error={overview.error} />
  if (!overview.data) return null
  return <div className="role-widget"><RoleTile role={role} total={overview.data[role]} range={range} className="" /></div>
}

export function WidgetBody({ type, config, range }: { type: string; config: Config; range: Range }) {
  const widgetRange = (config.range as Range) || range
  switch (type) {
    case 'status': return <Status_ />
    case 'health_banner': return <HealthBanner />
    case 'network_summary': return <NetworkSummary />
    case 'traffic_summary': return <TrafficSummary range={widgetRange} />
    case 'devices_tile': return <DevicesTile />
    case 'ports_tile': return <PortsTile />
    case 'alerts_tile': return <AlertsTile />
    case 'traffic_tile': return <TrafficTile range={widgetRange} />
    case 'attention': return <AttentionModule />
    case 'recent_changes': return <RecentChanges />
    case 'live_network': return <LiveNetwork />
    case 'busiest_ports': return <BusiestPorts />
    case 'devices_down': return <DevicesDown />
    case 'stat': return <Stat config={config} />
    case 'devices': return <Devices config={config} />
    case 'sensors': return <Sensors config={config} />
    case 'checks': return <Checks config={config} />
    case 'bills': return <Bills config={config} />
    case 'traffic': return <Traffic range={widgetRange} config={config} />
    case 'role_traffic': return <RoleWidget role={config.role === 'exchange' ? 'exchange' : 'uplink'} range={widgetRange} />
    case 'device_graph': return <DeviceGraph config={config} range={widgetRange} />
    case 'port_graph': return <PortGraph config={config} range={widgetRange} />
    case 'reading': return <Reading config={config} range={widgetRange} />
    case 'heatmap': return <Heatmap config={config} />
    case 'map': return <Suspense fallback={<p role="status" className="loading">Loading…</p>}><NetworkMap embedded /></Suspense>
    case 'top_ports': case 'ports': return <TopPorts config={config} />
    case 'top_devices': return <TopDevices config={config} />
    case 'talkers': return <TopTalkers showEmpty />
    case 'alerts': return <Alerts config={config} />
    case 'alert_boxes': return <AlertBoxes config={config} />
    case 'alert_history': return <AlertHistory />
    case 'events': return <Log kind="events" config={config} />
    case 'syslog': return <Log kind="syslog" config={config} />
    case 'alert_log': return <Log kind="alerts" config={config} />
    case 'clock': return <ClockWidget config={config} />
    case 'note': return config.text ? <p className="widget-note">{config.text}</p> : <Empty>Write something in this widget's settings.</Empty>
    case 'links': return <Links config={config} />
    case 'down': return <Devices config={{ status: 'problems' }} />
  }
  return <Empty>This kind of widget is no longer available.</Empty>
}
