import { Menu } from '../components/Shell'
import { monthlyReportLink, reportMonths } from '../lib/monthly'
import { vlanColumns } from '../device/vlanMembers'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { useEffect, useState } from 'react'
import { Link, useNavigate, useParams, useSearchParams } from 'react-router-dom'
import type { Range } from '../charts/RangeSelect'
import { UPlotChart } from '../charts/UPlotChart'
import { ConfigBackup } from '../components/ConfigBackup'
import { Card, Confirm, DeviceStatus, usePageTitle } from '../components/ui'
import { VendorLogo } from '../components/VendorLogo'
import { AlertLog, EventLog } from '../device/ActivityLog'
import { attr, AttrTable } from '../device/AttrTable'
import { DataTab } from '../device/DataTab'
import { DeviceFields } from '../device/DeviceFields'
import { DeviceNotes } from '../device/DeviceNotes'
import { Subnav, useSubsection } from '../device/Subnav'
import { LogViewer } from '../components/LogViewer'
import { AppWindow, Bell, BellRing, ChartLine, Database, EthernetPort, FileCode, HeartPulse, History, LoaderCircle, Layers, LayoutDashboard, Package, Route, ScrollText, ShieldCheck, Terminal } from 'lucide-react'
import { SyslogHelp } from './Operations'
import { ProblemList } from './Problems'
import { GraphsTab } from '../device/GraphsTab'
import { HealthPanel } from '../device/HealthPanel'
import { HealthTab } from '../device/HealthTab'
import { AppsTab } from '../device/AppsTab'
import { PortsPanel } from '../device/PortsPanel'
import { deviceRole, printerReadings, tapeReadings, upsReadings } from '../device/role'
import { TapePanel, tapeSummary } from '../device/TapePanel'
import { VpnTab, vpnPeers } from '../device/VpnPanel'
import { PrinterGraphs, PrinterPanel, printerSummary, UpsGraphs, UpsPanel, upsSummary } from '../device/RolePanels'
import { PortsTab } from '../device/PortsTab'
import { api } from '../lib/api'
import { ago, bits, count, duration } from '../lib/format'
import { portPath } from '../lib/ports'
import { deviceName, type Alert, type Device, type DeviceEvent, type Entity, type Port, type RangeResult, type Problem } from '../lib/types'
import { AlertTable } from './Alerts'
import { EntityTabs } from './Entities'
import { brandName } from '../lib/brand'

const percent = (v: number) => `${Math.round(v)}%`
const ms = (v: number) => `${v.toFixed(1)} ms`

const HEALTH_KINDS = ['processor', 'memory', 'storage', 'sensor', 'status', 'power', 'load', 'diskio', 'printer_supply', 'custom']
const INVENTORY_KINDS = ['inventory', 'hr_device', 'virtual_machine', 'package']
// Shown on the Apps tab, or not at all: processes are too many and change too often to be useful here.
const APP_KINDS = ['service', 'process', 'app_metric', 'app_version', 'runtime']
// These have their own places on this page: under Ports and VLANs, or on a tape library's own panel.
const PORT_KINDS = ['ip_address', 'arp', 'fdb', 'neighbour', 'vlan', 'port_duplex', 'netstat', 'tape_slot', 'vpn_network']

function Facts({ d }: { d: Device }) {
  const pingOnly = d.snmp_version === 'none'
  const rows: [string, React.ReactNode, boolean?][] = [
    ['Vendor', d.vendor || 'Generic SNMP device'],
    // What the device is, said plainly, before its own long description of itself.
    ...(d.hardware ? [['Hardware', d.hardware]] as [string, React.ReactNode][] : []),
    ...(d.os || d.os_version ? [['Operating system', [d.os, d.os_version].filter(Boolean).join(' ')]] as [string, React.ReactNode][] : []),
    ...(d.serial ? [['Serial number', d.serial, true]] as [string, React.ReactNode, boolean][] : []),
    ['Type', d.device_type ? d.device_type.charAt(0).toUpperCase() + d.device_type.slice(1) : '–'],
    ['System', d.sys_descr || '–'],
    ['System name', d.sys_name || '–'],
    ['Location', d.sys_location || '–'],
    ['Contact', d.sys_contact || '–'],
    ['Address', pingOnly ? d.host : `${d.host}:${d.port}`, true],
    ...(pingOnly ? [] : [['Uptime', d.status === 'up' && d.uptime_s > 0 ? duration(d.uptime_s) : '–']] as [string, React.ReactNode][]),
    ['Last restart', !pingOnly && d.status === 'up' && d.uptime_s > 0 && d.last_polled_at ? new Date(new Date(d.last_polled_at).getTime() - d.uptime_s * 1000).toLocaleString() : '–'],
    ['Polling', `${pingOnly ? 'Ping only, SNMP is off' : `SNMP v${d.snmp_version}`}, every ${d.poll_interval_s} s${d.collector_site ? `, from ${d.collector_site}` : ''}`],
    ['Last polled', d.last_polled_at ? `${ago(d.last_polled_at)}, took ${d.last_poll_ms} ms` : 'Not yet'],
    ['Latency', d.latency_ms == null ? '–' : ms(d.latency_ms)],
  ]
  // A ping tells us nothing about what the device is, so those rows would only say so.
  const pingRows: [string, React.ReactNode][] = [
    ['Packet loss', d.ping_loss == null ? 'Not measured' : `${Math.round(d.ping_loss)}% in the last burst, ${(d.ping_loss_avg ?? 0).toFixed(1)}% lately`],
    ['Jitter', d.ping_jitter_ms == null ? '–' : `${d.ping_jitter_ms.toFixed(1)} ms`],
  ]
  const shown = pingOnly ? [...rows.filter(([label]) => ['Address', 'Polling', 'Last polled', 'Latency'].includes(label)), ...pingRows] : rows
  return (
    <section className="panel">
      <h2 className="panel-title">About this device</h2>
      <dl className="device-facts">
        {shown.map(([label, value, mono]) => <div key={label}><dt>{label}</dt><dd className={mono ? 'mono' : undefined}>{value}</dd></div>)}
      </dl>
    </section>
  )
}

function MiniGraph({ title, data, fmt, yMax, colors = ['--series-1'], src }: { title: string; data: RangeResult | undefined; fmt: (v: number) => string; yMax?: number; colors?: string[]; src: string }) {
  return (
    <section className="panel">
      <h2 className="panel-title">{title}</h2>
      <div className="chart mini"><UPlotChart data={data} colors={colors} fmt={fmt} yMax={yMax} label={title} compact history={{ src, yMax }} /></div>
    </section>
  )
}

const LOG_ITEMS = [
  { key: 'events', label: 'Event log', icon: History },
  { key: 'syslog', label: 'Syslog', icon: Terminal },
  { key: 'alerts', label: 'Alert log', icon: BellRing },
  { key: 'config', label: 'Configuration', icon: FileCode },
]

function DeviceLogs({ deviceId, isAdmin, canConfig }: { deviceId: string; isAdmin: boolean; canConfig: boolean }) {
  const items = LOG_ITEMS.filter(item => item.key !== 'config' || canConfig)
  const [active, open] = useSubsection(items)
  return (
    <>
      <Subnav label="Log sections" items={items} active={active} onOpen={open} />
      {active === 'events' && <LogViewer kind="events" deviceId={deviceId} />}
      {active === 'syslog' && <LogViewer kind="syslog" deviceId={deviceId} emptyHelp={<SyslogHelp isAdmin={isAdmin} />} />}
      {active === 'alerts' && <LogViewer kind="alerts" deviceId={deviceId} />}
      {active === 'config' && <div className="grid"><ConfigBackupOrHelp deviceId={deviceId} /></div>}
    </>
  )
}

function ConfigBackupOrHelp({ deviceId }: { deviceId: string }) {
  return <ConfigBackup deviceId={deviceId} showWhenOff />
}

export function DeviceDetail({ canWrite, canPoll, canMaintain, canAck, isAdmin, canConfig }: { canWrite: boolean; canPoll: boolean; canMaintain: boolean; canAck: boolean; isAdmin: boolean; canConfig: boolean }) {
  const { id = '' } = useParams()
  const navigate = useNavigate()
  const queryClient = useQueryClient()
  const [params, setParams] = useSearchParams()
  const tab = params.get('tab') ?? 'overview'
  const openTab = (next: string, sub?: string) => setParams(next === 'overview' ? {} : sub ? { tab: next, sub } : { tab: next })
  const [range] = useState<Range>('24h')
  const [confirming, setConfirming] = useState(false)
  const base = `/devices/${id}`
  // While a poll someone asked for is under way: when it was asked, and the poll time shown then.
  const [polling, setPolling] = useState<{ since: number; was: string | null } | null>(null)
  const device = useQuery({ queryKey: ['device', id], queryFn: () => api.get<Device>(base), refetchInterval: polling ? 2_000 : 10_000 })
  const ports = useQuery({ queryKey: ['device-ports', id], queryFn: () => api.get<Port[]>(`${base}/ports`), refetchInterval: 15_000 })
  const problems = useQuery({ queryKey: ['problems', 'device', id], queryFn: () => api.get<Problem[]>(`${base}/problems`), refetchInterval: 30_000 })
  const events = useQuery({ queryKey: ['device-events', id], queryFn: () => api.get<DeviceEvent[]>(`${base}/events`), refetchInterval: 15_000 })
  const syslog = useQuery({ queryKey: ['device-syslog', id], queryFn: () => api.get<{ items: { id: number; app: string; message: string; at: string }[] }>(`/logs/syslog?device=${id}&limit=12`), refetchInterval: 60_000 })
  const entities = useQuery({ queryKey: ['device-entities', id], queryFn: () => api.get<Entity[]>(`${base}/entities`), refetchInterval: 60_000 })
  const traffic = useQuery({ queryKey: ['device-traffic', id, range], queryFn: () => api.get<RangeResult>(`${base}/metrics?kind=traffic&range=${range}`), refetchInterval: 30_000, placeholderData: prev => prev })
  const cpu = useQuery({ queryKey: ['device-cpu', id, range], queryFn: () => api.get<RangeResult>(`${base}/metrics?kind=cpu&range=${range}`), refetchInterval: 30_000, placeholderData: prev => prev })
  const pingLoss = useQuery({ queryKey: ['device-ping-loss', id, range], queryFn: () => api.get<RangeResult>(`${base}/metrics?kind=ping_loss&range=${range}`), enabled: device.data?.snmp_version === 'none', refetchInterval: 30_000 })
  const latency = useQuery({ queryKey: ['device-latency', id, range], queryFn: () => api.get<RangeResult>(`${base}/metrics?kind=latency&range=${range}`), refetchInterval: 30_000, placeholderData: prev => prev })
  const memoryEntity = entities.data?.find(e => e.kind === 'memory' && e.value != null)
  const memory = useQuery({
    queryKey: ['device-memory', id, memoryEntity?.id, range],
    enabled: !!memoryEntity,
    refetchInterval: 60_000,
    placeholderData: prev => prev,
    queryFn: () => api.get<RangeResult>(`${base}/metrics?kind=entity&entity=${memoryEntity?.id}&range=${range}`),
  })
  const alerts = useQuery({ queryKey: ['device-alerts', id], queryFn: () => api.get<Alert[]>(`/alerts?device=${id}`), refetchInterval: 15_000 })
  const resolved = useQuery({ queryKey: ['device-alert-history', id], queryFn: () => api.get<Alert[]>(`/alerts/history?device=${id}`), refetchInterval: 60_000 })
  const [pingConfirm, setPingConfirm] = useState(false)
  const pingOnly = useMutation({
    mutationFn: () => api.patch(base, { host: device.data?.host, port: device.data?.port, display_name: device.data?.display_name, poll_interval_s: device.data?.poll_interval_s, collector_site: device.data?.collector_site, parent_id: device.data?.parent_id, force: true, snmp: { version: 'none' } }),
    onSuccess: () => { setPingConfirm(false); queryClient.invalidateQueries({ queryKey: ['device', id] }); queryClient.invalidateQueries({ queryKey: ['devices'] }); queryClient.invalidateQueries({ queryKey: ['device-entities', id] }); queryClient.invalidateQueries({ queryKey: ['device-ports', id] }); openTab('overview') },
  })
  const say = (text: string) => window.dispatchEvent(new CustomEvent('nocone:toast', { detail: text }))
  const poll = useMutation({
    mutationFn: () => api.post(`${base}/poll`),
    onMutate: () => setPolling({ since: Date.now(), was: device.data?.last_polled_at ?? null }),
    onError: (e: Error) => { setPolling(null); say(`Couldn't start a poll: ${e.message}`) },
  })
  // The poll runs on the server, so the page watches for the device's poll time to change.
  const polledAt = device.data?.last_polled_at ?? null
  useEffect(() => {
    if (!polling) return
    if (polledAt !== polling.was) {
      const d = device.data
      setPolling(null)
      say(!d ? 'Polled' : d.status === 'up' ? `Polled in ${(d.last_poll_ms / 1000).toFixed(1)} s` : d.status === 'snmp_down' ? 'Polled: it answers ping but not SNMP' : 'Polled: no answer')
      for (const key of ['device-entities', 'device-ports', 'device-events']) queryClient.invalidateQueries({ queryKey: [key, id] })
      return
    }
    const timer = setTimeout(() => { setPolling(null); say('No result yet. The device is slow to answer, so the page will update when the poll ends.') }, Math.max(0, polling.since + 120_000 - Date.now()))
    return () => clearTimeout(timer)
  }, [polling, polledAt, device.data, id, queryClient])
  const maintenance = useMutation({
    mutationFn: (minutes: number) => api.post(`${base}/maintenance`, { minutes }),
    onSuccess: () => queryClient.invalidateQueries({ queryKey: ['device', id] }),
  })
  const remove = useMutation({
    mutationFn: () => api.delete(base),
    onSuccess: () => {
      queryClient.removeQueries({ queryKey: ['device', id] })
      queryClient.invalidateQueries({ queryKey: ['devices'] })
      queryClient.invalidateQueries({ queryKey: ['overview'] })
      navigate('/devices')
    },
  })
  usePageTitle(device.data ? deviceName(device.data) : 'Device')

  if (device.isPending) return <p role="status" className="loading">Loading…</p>
  if (device.isError) return <div className="card empty"><h2>{device.error.message}</h2><Link className="btn" to="/devices">Back to devices</Link></div>
  const d = device.data
  const portList = ports.data ?? []
  const entityList = entities.data ?? []
  const inTotal = portList.reduce((sum, p) => sum + p.in_bps, 0)
  const outTotal = portList.reduce((sum, p) => sum + p.out_bps, 0)
  const openAlerts = alerts.data ?? []
  // A UPS or a printer leads with what it's for, where a switch or router leads with its ports.
  const role = d.snmp_version === 'none' ? null : deviceRole(entityList)
  const roleFigures = role === 'ups' ? upsSummary(upsReadings(entityList)) : role === 'printer' ? printerSummary(printerReadings(entityList)) : role === 'tape' ? tapeSummary(tapeReadings(entityList)) : []
  const vpn = vpnPeers(entityList)
  const vpnDown = vpn.filter(e => e.state === 'critical').length
  const has = (kinds: string[]) => entityList.some(e => kinds.includes(e.kind))
  const vlans = entityList.filter(e => e.kind === 'vlan')
  const hasNetwork = entityList.some(e => !HEALTH_KINDS.includes(e.kind) && !INVENTORY_KINDS.includes(e.kind) && !PORT_KINDS.includes(e.kind) && !APP_KINDS.includes(e.kind))
  const services = entityList.filter(e => e.kind === 'service')
  const tabs = [
    { key: 'overview', label: 'Overview', icon: LayoutDashboard, show: true },
    { key: 'graphs', label: 'Graphs', icon: ChartLine, show: true },
    { key: 'health', label: 'Health', icon: HeartPulse, show: has(HEALTH_KINDS) },
    { key: 'ports', icon: EthernetPort, label: `Ports (${count(portList.length)})`, show: d.snmp_version !== 'none' && !(role === 'tape' && portList.length === 0) },
    { key: 'vpn', icon: ShieldCheck, label: vpnDown ? `VPN (${vpnDown} down)` : `VPN (${count(vpn.length)})`, show: vpn.length > 0 },
    { key: 'vlans', icon: Layers, label: `VLANs (${count(vlans.length)})`, show: vlans.length > 0 },
    { key: 'network', label: 'Routing and more', icon: Route, show: hasNetwork },
    { key: 'apps', icon: AppWindow, label: services.some(s => s.state !== 'ok') ? `Apps (${services.filter(s => s.state !== 'ok').length} down)` : 'Apps', show: services.length > 0 || entityList.some(e => e.kind === 'runtime') },
    { key: 'inventory', label: 'Inventory', icon: Package, show: has(INVENTORY_KINDS) },
    { key: 'logs', label: 'Logs', icon: ScrollText, show: true },
    { key: 'alerts', icon: Bell, label: openAlerts.length ? `Alerts (${openAlerts.length})` : 'Alerts', show: true },
    { key: 'data', icon: Database, label: 'Data', show: true },
  ].filter(t => t.show)
  const active = tabs.some(t => t.key === tab) ? tab : 'overview'
  const openPort = (portId: string) => navigate(portPath(id, portId))

  return (
    <>
      <header className="device-hero">
        <div className="device-identity">
          <VendorLogo identity={d} size={30} withInitial tile />
          <div className="device-title">
            <h1>{deviceName(d)}</h1>
            <p>{[[d.vendor, d.hardware].filter(Boolean).join(' '), d.sys_location].filter(Boolean).join(' · ') || d.host}</p>
          </div>
          <DeviceStatus device={d} />
        </div>
        <div className="device-actions">
          {!role && portList.length > 0 && <span className="device-rate" aria-label={`Now ${bits(inTotal)} in and ${bits(outTotal)} out`}><i className="in" />{bits(inTotal)}<i className="out" />{bits(outTotal)}</span>}
          <a className="btn" href={monthlyReportLink(reportMonths()[1].value, `device:${id}`)} target="_blank" rel="noreferrer" title="Last month for this device: availability, outages, load, health, traffic, alerts and changes">Monthly report</a>
          {canPoll && <button className="btn" disabled={poll.isPending || !!polling} aria-busy={!!polling} onClick={() => poll.mutate()}>{polling ? <><LoaderCircle size={14} className="spin" aria-hidden="true" /> Polling…</> : 'Poll now'}</button>}
          {canWrite && <Link className="btn" to={`/devices/${id}/edit`}>Edit</Link>}
          <Menu align="right" label="Actions">
            <div className="menu-note"><span>Connect</span></div>
            {['ssh', 'telnet', 'https', 'http'].map(scheme => <a key={scheme} href={`${scheme}://${d.host.includes(':') ? `[${d.host}]` : d.host}`}>{scheme === 'ssh' ? 'SSH' : scheme === 'telnet' ? 'Telnet' : scheme.toUpperCase()}</a>)}
            {canPoll && <><div className="menu-note"><span>Check</span></div><Link to={`/paths?host=${encodeURIComponent(d.host)}`}>Trace path</Link></>}
            {canMaintain && (
              <>
                <div className="menu-note"><span>Maintenance</span></div>
                {d.maintenance_until
                  ? <button type="button" disabled={maintenance.isPending} onClick={() => maintenance.mutate(0)}>End maintenance</button>
                  : [[60, '1 hour'], [240, '4 hours'], [1440, '24 hours']].map(([minutes, label]) => <button type="button" key={minutes} disabled={maintenance.isPending} onClick={() => maintenance.mutate(Number(minutes))}>{label}</button>)}
              </>
            )}
            {canWrite && (
              <>
                <div className="menu-note"><span>Device</span></div>
                {d.snmp_version !== 'none' && <button type="button" onClick={() => setPingConfirm(true)}>Monitor by ping only</button>}
                <button type="button" className="menu-danger" onClick={() => setConfirming(true)}>Delete</button>
              </>
            )}
          </Menu>
        </div>
      </header>
      <div className="device-summary">
        {d.snmp_version === 'none' ? (
          <>
            <div><span>Latency</span><strong>{d.latency_ms == null ? '–' : `${d.latency_ms.toFixed(1)} ms`}</strong></div>
            <div><span>Packet loss</span><strong>{d.ping_loss_avg == null ? '–' : `${d.ping_loss_avg.toFixed(1)}%`}</strong></div>
            <div><span>Jitter</span><strong>{d.ping_jitter_ms == null ? '–' : `${d.ping_jitter_ms.toFixed(1)} ms`}</strong></div>
          </>
        ) : (
          <>
            {role ? roleFigures.map(([label, value, bad]) => <div key={label}><span>{label}</span><strong className={bad ? 'hero-bad' : undefined}>{value}</strong></div>) : (
              <>
                <div><span>Ports up</span><button type="button" className="ipam-link" onClick={() => openTab('ports')}><strong>{count(d.ports_up)} / {count(d.ports_total)}</strong></button></div>
                <div><span>Traffic</span><strong>{bits(inTotal)} in, {bits(outTotal)} out</strong></div>
                <div><span>CPU</span><strong>{d.cpu_percent == null ? '–' : `${Math.round(d.cpu_percent)}%`}</strong></div>
                {vpn.length > 0 && <div><span>VPN tunnels</span><button type="button" className="ipam-link" onClick={() => openTab('vpn')}><strong className={vpnDown ? 'hero-bad' : undefined}>{vpn.length - vpnDown} / {vpn.length} up</strong></button></div>}
              </>
            )}
            <div><span>Latency</span><strong>{d.latency_ms == null ? '–' : `${d.latency_ms.toFixed(1)} ms`}</strong></div>
            {(!role || d.uptime_s > 0) && <div><span>Uptime</span><strong>{d.status === 'up' ? duration(d.uptime_s) : '–'}</strong></div>}
          </>
        )}
        <div><span>Active alerts</span><button type="button" className="ipam-link" onClick={() => openTab('alerts')}><strong className={openAlerts.length ? 'hero-bad' : undefined}>{count(openAlerts.length)}</strong></button></div>
        <div><span>Last polled</span><strong>{ago(d.last_polled_at)}</strong></div>
      </div>
      <nav className="device-tabs" aria-label="Device sections">
        {tabs.map(t => <button type="button" key={t.key} aria-current={t.key === active ? 'page' : undefined} onClick={() => openTab(t.key)}><t.icon size={15} aria-hidden="true" />{t.label}</button>)}
      </nav>
      {d.maintenance_until && <div className="warn" style={{ marginBottom: 14 }} role="status">In maintenance until {new Date(d.maintenance_until).toLocaleString()}. New alerts and notifications are held.</div>}
      {(d.status === 'down' || d.status === 'snmp_down') && <div className="notice" role="alert">{d.status_reason || 'The device is not responding.'}</div>}
      {d.profile_id === 'generic' && d.snmp_version !== 'none' && d.status === 'up' && (
        <p className="model-note">{brandName()} doesn't recognise this model yet, so it shows standard data only: ports, traffic and uptime, without the vendor's own sensors. <Link to={isAdmin ? '/settings/profiles' : '/profiles'}>How to get it supported</Link></p>
      )}
      {remove.isError && <div className="notice" role="alert">{remove.error.message}</div>}

      {active === 'overview' && (
        <>
        {/* Two columns: what's happening on the device on the left, what it is and how its parts are
            on the right. Three columns never ended level, since health can be short or very long. */}
        <div className="device-layout">
          <div className="device-main">
            {(problems.data ?? []).length > 0 && <section className="panel"><h2 className="panel-title">Problems found<Link className="btn small" to={`/problems?device=${id}`}>All problems</Link></h2><ProblemList problems={problems.data ?? []} canAck={canAck} hideDevice /></section>}
            {role === 'ups' && <UpsPanel deviceId={id} entities={entityList} onOpenHealth={() => openTab('health')} />}
            {role === 'printer' && <PrinterPanel deviceId={id} entities={entityList} onOpenHealth={() => openTab('health')} />}
            {role === 'tape' && <TapePanel entities={entityList} onOpenHealth={() => openTab('health')} onOpenEvents={() => openTab('logs')} />}
            {vpnDown > 0 && <div className="notice" role="alert">{vpnDown === 1 ? 'One site-to-site VPN tunnel is down.' : `${vpnDown} site-to-site VPN tunnels are down.`} <button type="button" className="ipam-link" onClick={() => openTab('vpn')}>Show them</button></div>}
            {/* Its network card's one port says little about a UPS or a printer, so ports keep to their tab. */}
            {!role && portList.length > 0 && <PortsPanel ports={portList} onOpenPorts={() => openTab('ports')} onSelect={openPort} />}
            {!role && portList.length > 0 && (
              <section className="panel">
                <h2 className="panel-title">Traffic</h2>
                <div className="chart"><UPlotChart data={traffic.data} colors={['--series-1', '--series-2']} fmt={bits} area label="Device traffic" compact history={{ src: `${base}/metrics?kind=traffic`, area: true }} /></div>
              </section>
            )}
            <div className="device-graphs">
              {role === 'ups' && <UpsGraphs deviceId={id} entities={entityList} range={range} />}
              {role === 'printer' && <PrinterGraphs deviceId={id} entities={entityList} range={range} />}
              {d.snmp_version !== 'none' && cpu.data?.series.length && (!role || d.cpu_percent != null) ? <MiniGraph title="Processors" data={cpu.data} fmt={percent} yMax={100} src={`${base}/metrics?kind=cpu`} /> : null}
              {memoryEntity && <MiniGraph title="Memory" data={memory.data} fmt={percent} yMax={100} src={`${base}/metrics?kind=entity&entity=${memoryEntity.id}`} />}
              <MiniGraph title="Latency" data={latency.data} fmt={ms} src={`${base}/metrics?kind=latency`} />
              {d.snmp_version === 'none' && <MiniGraph title="Packet loss" data={pingLoss.data} fmt={v => `${v.toFixed(0)}%`} src={`${base}/metrics?kind=ping_loss`} />}
            </div>
            {/* The logs stay in the main column, so the side column's details sit beside them. */}
              <section className="panel">
                <h2 className="panel-title">Alert log<button type="button" className="btn small" onClick={() => openTab('alerts')}>All alerts</button></h2>
                <AlertLog active={openAlerts} resolved={resolved.data ?? []} limit={8} />
              </section>
              {!!syslog.data?.items.length && (
                <section className="panel">
                  <h2 className="panel-title">Syslog<button type="button" className="btn small" onClick={() => openTab('logs', 'syslog')}>All</button></h2>
                  <ul className="overview-syslog">
                    {syslog.data.items.map(line => <li key={line.id} title={line.message}><time className="dim nw" title={new Date(line.at).toLocaleString()}>{ago(line.at)}</time> {line.app && <b>{line.app}</b>} {line.message}</li>)}
                  </ul>
                </section>
              )}
              <section className="panel">
                <h2 className="panel-title">Events<button type="button" className="btn small" onClick={() => openTab('logs')}>All events</button></h2>
                <EventLog events={events.data ?? []} limit={12} />
              </section>
          </div>
          <div className="device-side">
            <Facts d={d} />
            {d.snmp_version !== 'none' && <HealthPanel deviceId={id} entities={entityList} ports={portList} cpu={cpu.data} onOpenHealth={() => openTab('health')} />}
            <DeviceFields deviceId={id} values={d.custom ?? {}} canWrite={canWrite} isAdmin={isAdmin} />
            <DeviceNotes deviceId={id} canWrite={canWrite} />
          </div>
        </div>
        </>
      )}

      {active === 'graphs' && <GraphsTab deviceId={id} isAdmin={isAdmin} entities={entityList} pingOnly={d.snmp_version === 'none'} />}
      {active === 'health' && <HealthTab deviceId={id} entities={entityList} />}
      {active === 'ports' && <PortsTab deviceId={id} device={d} ports={portList} entities={entityList} canWrite={canWrite} />}
      {active === 'vpn' && <VpnTab deviceId={id} entities={entityList} />}
      {active === 'vlans' && <section className="panel"><AttrTable items={[...vlans].sort((a, b) => Number(attr(a, ['vlan'])) - Number(attr(b, ['vlan'])))} columns={vlanColumns(id, portList)} empty="No VLANs found." searchLabel="Search VLANs" /></section>}
      {active === 'network' && <div className="grid"><EntityTabs deviceId={id} range={range} exclude={['Health', 'Inventory']} excludeKinds={PORT_KINDS} /></div>}
      {active === 'apps' && <AppsTab deviceId={id} entities={entityList} events={events.data ?? []} />}
      {active === 'inventory' && <div className="grid"><EntityTabs deviceId={id} range={range} only={['Inventory']} /></div>}

      {active === 'data' && <DataTab device={d} ports={portList} entities={entityList} />}
      {active === 'logs' && <DeviceLogs deviceId={d.id} isAdmin={isAdmin} canConfig={canConfig} />}

      {active === 'alerts' && (
        <div className="grid">
          <Card className="s12" title="Active alerts">{openAlerts.length ? <AlertTable alerts={openAlerts} canAck={canAck} hideDevice /> : <p className="dim">Nothing needs attention.</p>}</Card>
          <section className="panel s12"><h2 className="panel-title">History</h2><AlertLog active={[]} resolved={resolved.data ?? []} /></section>
        </div>
      )}
      {pingOnly.isError && <div className="notice" role="alert">{pingOnly.error.message}</div>}
      <Confirm open={pingConfirm} title={`Monitor ${deviceName(d)} by ping only?`} body={`${brandName()} stops using SNMP on this device. Its ports, sensors and health readings go away, along with any alerts on them, and its SNMP login is forgotten. You'll get up or down, latency, packet loss and jitter. To go back, edit the device and enter its SNMP details: ports return with their graphs.`} confirm="Use ping only" onConfirm={() => pingOnly.mutate()} onCancel={() => setPingConfirm(false)} busy={pingOnly.isPending} />
      <Confirm open={confirming} title={`Delete ${deviceName(d)}?`} body="Polling stops, and its ports and events are removed. Stored graphs are kept until they age out." confirm="Delete device" busy={remove.isPending} onConfirm={() => remove.mutate()} onCancel={() => setConfirming(false)} />
    </>
  )
}
