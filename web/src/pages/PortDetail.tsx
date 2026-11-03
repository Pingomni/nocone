import { Bell, BellRing, ChartLine, Globe, History, Network, Table2, Waypoints, Zap } from 'lucide-react'
import { useQuery } from '@tanstack/react-query'
import { Link, useParams, useSearchParams } from 'react-router-dom'
import { Sparkline } from '../charts/Sparkline'
import { Status, usePageTitle } from '../components/ui'
import { AlertLog, EventLog } from '../device/ActivityLog'
import { attr, AttrTable } from '../device/AttrTable'
import { ADDRESS_COLUMNS, ARP_COLUMNS, FDB_COLUMNS, NEIGHBOUR_COLUMNS } from '../device/PortsTab'
import { LivePort } from '../device/LivePort'
import { PeriodRow } from '../device/PeriodGraphs'
import { api } from '../lib/api'
import { ago, bits, speed } from '../lib/format'
import { isPhysical, mentionsPort, packetRate, portState, PORT_STATE_LABEL, dataSize } from '../lib/ports'
import { deviceName, type Alert, type Device, type DeletedPort, type DeviceEvent, type Entity, type Port, type RangeResult } from '../lib/types'
import { AlertTable } from './Alerts'

const BASE_TABS = [
  { key: 'graphs', label: 'Graphs', icon: ChartLine },
  { key: 'live', label: 'Real time', icon: Zap },
  { key: 'alerts', label: 'Alerts', icon: Bell },
  { key: 'alert-log', label: 'Alert log', icon: BellRing },
  { key: 'events', label: 'Events', icon: History },
]

// What's known about each port is held under its name, in whichever attribute the profile uses.
const onPort = (e: Entity, name: string) => attr(e, ['port', 'local_port']) === name

interface PortGraphs {
  times: number[]
  ports: Record<string, { in: (number | null)[]; out: (number | null)[] }>
}

const errorRate = (v: number) => `${v.toFixed(v >= 10 || v === 0 ? 0 : 2)}/s`

export function PortDetail({ canAck }: { canAck: boolean }) {
  const { id = '', portId = '' } = useParams()
  const [params, setParams] = useSearchParams()
  const device = useQuery({ queryKey: ['device', id], queryFn: () => api.get<Device>(`/devices/${id}`), refetchInterval: 30_000 })
  const ports = useQuery({ queryKey: ['device-ports', id], queryFn: () => api.get<Port[]>(`/devices/${id}/ports`), refetchInterval: 15_000 })
  const graphs = useQuery({ queryKey: ['port-graphs', id], queryFn: () => api.get<PortGraphs>(`/devices/${id}/ports/graphs?range=24h`), refetchInterval: 120_000 })
  const alerts = useQuery({ queryKey: ['device-alerts', id], queryFn: () => api.get<Alert[]>(`/alerts?device=${id}`), refetchInterval: 15_000 })
  const history = useQuery({ queryKey: ['device-alert-history', id], queryFn: () => api.get<Alert[]>(`/alerts/history?device=${id}`), refetchInterval: 60_000 })
  const events = useQuery({ queryKey: ['device-events', id], queryFn: () => api.get<DeviceEvent[]>(`/devices/${id}/events`), refetchInterval: 30_000 })
  const entities = useQuery({ queryKey: ['device-entities', id], queryFn: () => api.get<Entity[]>(`/devices/${id}/entities`), refetchInterval: 60_000 })
  const live = ports.data?.find(p => p.id === portId)
  const removed = useQuery({ queryKey: ['deleted-ports', id], enabled: !!ports.data && !live, queryFn: () => api.get<DeletedPort[]>(`/devices/${id}/ports/deleted`) })
  const gone = live ? undefined : removed.data?.find(p => p.id === portId)
  // A port that has gone still has its graphs, so it gets the same page with what's still known.
  const port: Port | undefined = live ?? (gone && { ...gone, admin_up: false, oper_up: false, in_bps: 0, out_bps: 0, in_errors: 0, out_errors: 0, in_pps: 0, out_pps: 0, last_change_at: gone.deleted_at })
  usePageTitle(port ? port.name : 'Port')
  if (device.isError) return <div className="card empty"><h2>{device.error.message}</h2><Link className="btn" to="/devices">Back to devices</Link></div>
  if (ports.isError) return <div className="notice" role="alert">{ports.error.message}</div>
  if (!device.data || !ports.data) return <p role="status">Loading…</p>
  if (!live && removed.isPending) return <p role="status">Loading…</p>
  if (!port) return <div className="card empty"><h2>This port no longer exists</h2><p>It may have been removed from the device.</p><Link className="btn" to={`/devices/${id}?tab=ports`}>Back to the device's ports</Link></div>
  const state = portState(port)
  const mine = (kind: string) => (entities.data ?? []).filter(e => e.kind === kind && onPort(e, port.name))
  const addresses = mine('ip_address')
  const arp = mine('arp')
  const fdb = mine('fdb')
  const neighbours = mine('neighbour')
  const TABS = [
    ...BASE_TABS.filter(t => !gone || t.key !== 'live'),
    ...(addresses.length ? [{ key: 'addresses', label: 'IP addresses', icon: Globe }] : []),
    ...(arp.length ? [{ key: 'arp', label: 'ARP', icon: Waypoints }] : []),
    ...(fdb.length ? [{ key: 'fdb', label: 'MAC addresses', icon: Table2 }] : []),
    ...(neighbours.length ? [{ key: 'neighbours', label: 'Neighbours', icon: Network }] : []),
  ]
  const tab = TABS.some(t => t.key === params.get('tab')) ? (params.get('tab') as string) : 'graphs'
  const metric = (kind: string) => `/devices/${id}/metrics?kind=${kind}&port=${port.id}`
  const series = graphs.data?.ports[port.id]
  const spark: RangeResult | undefined = series && graphs.data ? { times: graphs.data.times, series: [{ name: 'In', values: series.in }, { name: 'Out', values: series.out }] } : undefined
  const about = (text: string) => mentionsPort(text, port.name)
  const openAlerts = (alerts.data ?? []).filter(a => about(a.message))
  const pastAlerts = (history.data ?? []).filter(a => about(a.message))
  const portEvents = (events.data ?? []).filter(e => about(e.message))
  return (
    <>
      <nav className="crumbs" aria-label="Breadcrumb">
        <Link to="/devices">Devices</Link><span aria-hidden="true">/</span>
        <Link to={`/devices/${id}`}>{deviceName(device.data)}</Link><span aria-hidden="true">/</span>
        <Link to={`/devices/${id}?tab=ports`}>Ports</Link>
      </nav>
      <header className={`port-hero ${state}`}>
        <div className="port-hero-name">
          <h1>{port.name || `#${port.if_index}`}</h1>
          {port.alias && <p>{port.alias}</p>}
          <div className="port-hero-tags">
            {gone ? <Status kind="off">Removed</Status> : <Status kind={state === 'up' ? 'good' : state === 'down' ? 'critical' : 'off'}>{PORT_STATE_LABEL[state]}</Status>}
            <span className="addr-type">{isPhysical(port) ? 'Physical' : 'Virtual'}</span>
          </div>
        </div>
        <div className="port-hero-graph">{spark ? <Sparkline data={spark} className="port-spark" label={`Traffic on ${port.name}, last 24 hours`} /> : <span className="dim">No graph yet</span>}</div>
        <dl className="port-hero-facts">
          <div><dt>In</dt><dd>{bits(port.in_bps)} <small>{packetRate(port.in_pps)}</small></dd></div>
          <div><dt>Out</dt><dd>{bits(port.out_bps)} <small>{packetRate(port.out_pps)}</small></dd></div>
          <div><dt>Speed</dt><dd>{speed(port.speed_bps)}</dd></div>
          <div><dt>MTU</dt><dd>{port.mtu || '–'}</dd></div>
          <div><dt>MAC address</dt><dd className="mono">{port.mac || '–'}</dd></div>
          <div><dt>Last change</dt><dd title={port.last_change_at ? new Date(port.last_change_at).toLocaleString() : undefined}>{port.last_change_at ? ago(port.last_change_at) : 'Not recently'}</dd></div>
        </dl>
      </header>
      {gone && <div className="warn" role="status" style={{ marginBottom: 12 }}>This port went from the device on {new Date(gone.deleted_at).toLocaleString()}. Its history is below, and it carries on if the port returns under the same name.</div>}
      <nav className="device-tabs" aria-label="Port sections">
        {TABS.map(t => {
          const count = t.key === 'alerts' ? openAlerts.length : 0
          return <button type="button" key={t.key} aria-current={t.key === tab ? 'page' : undefined} onClick={() => setParams({ tab: t.key })}><t.icon size={15} aria-hidden="true" />{t.label}{count > 0 ? ` (${count})` : ''}</button>
        })}
      </nav>
      {tab === 'graphs' && (
        <>
          <PeriodRow title="Traffic" path={metric('traffic')} fmt={bits} area totals={dataSize} />
          <PeriodRow title="Packets" path={metric('packets')} fmt={packetRate} note="Unicast, multicast and broadcast together. Starts when this version is installed" />
          <PeriodRow title="Errors" path={metric('errors')} fmt={errorRate} note="Starts when this version is installed" />
        </>
      )}
      {tab === 'live' && <LivePort deviceId={id} port={port} />}
      {tab === 'alerts' && <section className="panel"><h2 className="panel-title">Active alerts on this port</h2>{openAlerts.length ? <AlertTable alerts={openAlerts} canAck={canAck} hideDevice /> : <p className="dim">Nothing needs attention on this port.</p>}</section>}
      {tab === 'alert-log' && <section className="panel"><h2 className="panel-title">Alert log</h2><AlertLog active={openAlerts} resolved={pastAlerts} /></section>}
      {tab === 'addresses' && <section className="panel"><AttrTable items={addresses} columns={ADDRESS_COLUMNS} empty="No addresses." searchLabel="Search addresses" /></section>}
      {tab === 'arp' && <section className="panel"><AttrTable items={arp} columns={ARP_COLUMNS} empty="No entries." searchLabel="Search addresses or MACs" /></section>}
      {tab === 'fdb' && <section className="panel"><AttrTable items={fdb} columns={FDB_COLUMNS} empty="No entries." searchLabel="Search MAC addresses" /></section>}
      {tab === 'neighbours' && <section className="panel"><AttrTable items={neighbours} columns={NEIGHBOUR_COLUMNS} empty="No neighbours." searchLabel="Search neighbours" /></section>}
      {tab === 'events' && <section className="panel"><h2 className="panel-title">Events</h2><EventLog events={portEvents} /></section>}
    </>
  )
}
