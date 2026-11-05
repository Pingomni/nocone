import { Bell, BellRing, ChartLine, Database, Gauge, Globe, History, Layers, Network, Table2, Tags, Thermometer, Waypoints, Zap } from 'lucide-react'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Link, useParams, useSearchParams } from 'react-router-dom'
import { Sparkline } from '../charts/Sparkline'
import { Status, usePageTitle } from '../components/ui'
import { AlertLog, EventLog } from '../device/ActivityLog'
import { attr, AttrTable, type Column } from '../device/AttrTable'
import { FieldTable } from '../device/FieldTable'
import { valueText } from '../device/health'
import { ADDRESS_COLUMNS, ARP_COLUMNS, FDB_COLUMNS, NEIGHBOUR_COLUMNS } from '../device/PortsTab'
import { LivePort } from '../device/LivePort'
import { PeriodRow } from '../device/PeriodGraphs'
import { api } from '../lib/api'
import { ago, bits, count, speed } from '../lib/format'
import { dataSize, ifTypeName, isPhysical, mentionsPort, packetRate, portPath, portState, PORT_STATE_LABEL } from '../lib/ports'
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
const percentUse = (v: number) => `${v.toFixed(v >= 10 || v === 0 ? 0 : 1)}%`
const bytesEach = (v: number) => `${Math.round(v)} B`
const whole = (v: number) => count(Math.round(v))

// A table of what a device reports about this port, for kinds that have no page of their own.
const SENSOR_COLUMNS: Column[] = [
  { label: 'Sensor', text: e => e.name },
  { label: 'Now', render: e => (e.value == null ? '–' : valueText(e.value, e.unit)), text: e => String(e.value ?? '') },
]
const QOS_COLUMNS: Column[] = [
  { label: 'Class', text: e => e.name },
  { label: 'Direction', keys: ['direction'] },
  { label: 'Bit rate before policy', render: e => (e.attrs?.before_policy_bps ? bits(Number(e.attrs.before_policy_bps)) : '–'), text: e => e.attrs?.before_policy_bps ?? '' },
  { label: 'Bit rate after policy', render: e => (e.attrs?.after_policy_bps ? bits(Number(e.attrs.after_policy_bps)) : '–'), text: e => e.attrs?.after_policy_bps ?? '' },
  { label: 'Bytes dropped', render: e => (e.value == null ? '–' : count(e.value)), text: e => String(e.value ?? '') },
]

export function PortDetail({ canAck, canWrite }: { canAck: boolean; canWrite: boolean }) {
  const queryClient = useQueryClient()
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
  const ignore = useMutation({
    mutationFn: (ignored: boolean) => api.put(`/devices/${id}/ports/${portId}/ignored`, { ignored }),
    onSuccess: () => queryClient.invalidateQueries({ queryKey: ['device-ports', id] }),
  })
  const removed = useQuery({ queryKey: ['deleted-ports', id], enabled: !!ports.data && !live, queryFn: () => api.get<DeletedPort[]>(`/devices/${id}/ports/deleted`) })
  const gone = live ? undefined : removed.data?.find(p => p.id === portId)
  // A port that has gone still has its graphs, so it gets the same page with what's still known.
  const port: Port | undefined = live ?? (gone && { ...gone, admin_up: false, oper_up: false, in_bps: 0, out_bps: 0, in_errors: 0, out_errors: 0, in_pps: 0, out_pps: 0, descr: '', duplex: '', pvid: 0, trunk: false, in_discards: 0, out_discards: 0, in_unknown: 0, promiscuous: false, connector_present: false, has_ipv6: false, vlans: [], ignored: false, last_change_at: gone.deleted_at })
  usePageTitle(port ? port.name : 'Port')
  if (device.isError) return <div className="card empty"><h2>{device.error.message}</h2><Link className="btn" to="/devices">Back to devices</Link></div>
  if (ports.isError) return <div className="notice" role="alert">{ports.error.message}</div>
  if (!device.data || !ports.data) return <p role="status" className="loading">Loading…</p>
  if (!live && removed.isPending) return <p role="status" className="loading">Loading…</p>
  if (!port) return <div className="card empty"><h2>This port no longer exists</h2><p>It may have been removed from the device.</p><Link className="btn" to={`/devices/${id}?tab=ports`}>Back to the device's ports</Link></div>
  const state = portState(port)
  const mine = (kind: string) => (entities.data ?? []).filter(e => e.kind === kind && onPort(e, port.name))
  const addresses = mine('ip_address')
  const arp = mine('arp')
  const fdb = mine('fdb')
  const neighbours = mine('neighbour')
  const sensors = mine('sensor')
  const qos = mine('qos_class')
  const stack = (entities.data ?? []).filter(e => e.kind === 'port_stack' && (e.attrs?.parent === port.name || e.attrs?.child === port.name))
  const carriedBy = stack.filter(e => e.attrs?.child === port.name).map(e => e.attrs.parent)
  const carries = stack.filter(e => e.attrs?.parent === port.name).map(e => e.attrs.child)
  const vlanName = (vlan: number) => (entities.data ?? []).find(e => e.kind === 'vlan' && attr(e, ['vlan']) === String(vlan))?.attrs?.name
  const portByName = (name: string) => ports.data?.find(p => p.name === name)
  const TABS = [
    ...BASE_TABS.filter(t => !gone || t.key !== 'live'),
    ...(addresses.length ? [{ key: 'addresses', label: 'IP addresses', icon: Globe }] : []),
    ...(arp.length ? [{ key: 'arp', label: 'ARP', icon: Waypoints }] : []),
    ...(fdb.length ? [{ key: 'fdb', label: 'MAC addresses', icon: Table2 }] : []),
    ...(neighbours.length ? [{ key: 'neighbours', label: 'Neighbours', icon: Network }] : []),
    ...(sensors.length ? [{ key: 'sensors', label: 'Sensors', icon: Thermometer }] : []),
    ...(qos.length ? [{ key: 'qos', label: 'QoS', icon: Gauge }] : []),
    ...(stack.length ? [{ key: 'stack', label: 'Stack', icon: Layers }] : []),
    ...(port.vlans.length ? [{ key: 'vlans', label: `VLANs (${port.vlans.length})`, icon: Tags }] : []),
    { key: 'data', label: 'Data', icon: Database },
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
          {port.descr && port.descr !== port.name && <p className="port-descr">{port.descr}</p>}
          <div className="port-hero-tags">
            {gone ? <Status kind="off">Removed</Status> : <Status kind={state === 'up' ? 'good' : state === 'down' ? 'critical' : 'off'}>{PORT_STATE_LABEL[state]}</Status>}
            <span className="addr-type">{isPhysical(port) ? 'Physical' : 'Virtual'}</span>
            {port.has_ipv6 && <span className="addr-type">IPv6</span>}
            {port.ignored && <span className="addr-type">Alerts off</span>}
            {canWrite && live && <Link className="btn small" to={`/bills/new?port=${port.id}&device=${id}`}>Create bill</Link>}
            {canWrite && live && <button type="button" className="btn small" disabled={ignore.isPending} onClick={() => ignore.mutate(!port.ignored)}>{port.ignored ? 'Turn alerts on' : 'Turn alerts off'}</button>}
            {port.promiscuous && <span className="addr-type">Promiscuous</span>}
          </div>
        </div>
        <div className="port-hero-graph">{spark ? <Sparkline data={spark} className="port-spark" label={`Traffic on ${port.name}, last 24 hours`} /> : <span className="dim">No graph yet</span>}</div>
        <dl className="port-hero-facts">
          <div><dt>In</dt><dd>{bits(port.in_bps)} <small>{packetRate(port.in_pps)}</small></dd></div>
          <div><dt>Out</dt><dd>{bits(port.out_bps)} <small>{packetRate(port.out_pps)}</small></dd></div>
          <div><dt>Speed</dt><dd>{speed(port.speed_bps)}{port.duplex && <small>{port.duplex} duplex</small>}</dd></div>
          <div><dt>Type</dt><dd>{ifTypeName(port.if_type)}{port.mtu > 0 && <small>MTU {port.mtu}</small>}</dd></div>
          {(port.pvid > 0 || port.trunk) && <div><dt>VLAN</dt><dd>{port.pvid > 0 ? port.pvid : '–'}{port.trunk && <small>Trunk</small>}</dd></div>}
          <div><dt>MAC address</dt><dd className="mono">{port.mac || '–'}</dd></div>
          <div><dt>Last change</dt><dd title={port.last_change_at ? new Date(port.last_change_at).toLocaleString() : undefined}>{port.last_change_at ? ago(port.last_change_at) : 'Not recently'}</dd></div>
          <div><dt>Errors</dt><dd className={port.in_errors + port.out_errors > 0 ? 'hero-bad' : undefined}>{count(port.in_errors)} in, {count(port.out_errors)} out</dd></div>
          <div><dt>Discards</dt><dd className={port.in_discards + port.out_discards > 0 ? 'hero-warn' : undefined}>{count(port.in_discards)} in, {count(port.out_discards)} out</dd></div>
        </dl>
      </header>
      {ignore.isError && <div className="notice" role="alert" style={{ marginBottom: 12 }}>{ignore.error.message}</div>}
      {gone && <div className="warn" role="status" style={{ marginBottom: 12 }}>This port went from the device on {new Date(gone.deleted_at).toLocaleString()}. Its history is below, and it carries on if the port returns under the same name.</div>}
      <nav className="device-tabs" aria-label="Port sections">
        {TABS.map(t => {
          const count = t.key === 'alerts' ? openAlerts.length : 0
          return <button type="button" key={t.key} aria-current={t.key === tab ? 'page' : undefined} onClick={() => setParams({ tab: t.key })}><t.icon size={15} aria-hidden="true" />{t.label}{count > 0 ? ` (${count})` : ''}</button>
        })}
      </nav>
      {tab === 'graphs' && (
        <>
          <PeriodRow title="Traffic" path={metric('traffic')} fmt={bits} mirror totals={dataSize} />
          <PeriodRow title="IPv6 traffic" path={metric('ipv6')} fmt={bits} mirror totals={dataSize} emptyText="No IPv6 traffic recorded." />
          <PeriodRow title="Unicast packets" path={metric('unicast')} fmt={packetRate} mirror />
          <PeriodRow title="Multicast and broadcast packets" path={metric('nonunicast')} fmt={packetRate} mirror />
          <PeriodRow title="Packet size" path={metric('pktsize')} fmt={bytesEach} mirror note="Average" />
          {port.speed_bps > 0 && <PeriodRow title="Use" path={metric('percent')} fmt={percentUse} mirror note="Share of the port's speed" />}
          <PeriodRow title="Errors" path={metric('errors')} fmt={errorRate} mirror />
          <PeriodRow title="Discards" path={metric('discards')} fmt={errorRate} mirror />
          {isPhysical(port) && <PeriodRow title="Ethernet errors" path={metric('ethernet')} fmt={errorRate} note="The types that happened most" emptyText="No Ethernet errors recorded." />}
          {fdb.length > 0 && <PeriodRow title="MAC addresses learned" path={metric('fdb')} fmt={whole} />}
        </>
      )}
      {tab === 'live' && <LivePort deviceId={id} port={port} />}
      {tab === 'alerts' && <section className="panel"><h2 className="panel-title">Active alerts on this port</h2>{openAlerts.length ? <AlertTable alerts={openAlerts} canAck={canAck} hideDevice /> : <p className="dim">Nothing needs attention on this port.</p>}</section>}
      {tab === 'alert-log' && <section className="panel"><h2 className="panel-title">Alert log</h2><AlertLog active={openAlerts} resolved={pastAlerts} /></section>}
      {tab === 'addresses' && <section className="panel"><AttrTable items={addresses} columns={ADDRESS_COLUMNS} empty="No addresses." searchLabel="Search addresses" /></section>}
      {tab === 'arp' && <section className="panel"><AttrTable items={arp} columns={ARP_COLUMNS} empty="No entries." searchLabel="Search addresses or MACs" /></section>}
      {tab === 'fdb' && <section className="panel"><AttrTable items={fdb} columns={FDB_COLUMNS} empty="No entries." searchLabel="Search MAC addresses" /></section>}
      {tab === 'neighbours' && <section className="panel"><AttrTable items={neighbours} columns={NEIGHBOUR_COLUMNS} empty="No neighbours." searchLabel="Search neighbours" /></section>}
      {tab === 'sensors' && <section className="panel"><AttrTable items={sensors} columns={SENSOR_COLUMNS} empty="No sensors." searchLabel="Search sensors" /></section>}
      {tab === 'qos' && <section className="panel"><AttrTable items={qos} columns={QOS_COLUMNS} empty="No classes." searchLabel="Search classes" /></section>}
      {tab === 'stack' && (
        <section className="panel">
          <dl className="device-facts">
            {[['Runs over', carriedBy], ['Carries', carries]].map(([label, names]) => (names as string[]).length > 0 && (
              <div key={label as string}><dt>{label as string}</dt><dd className="stack-list">{(names as string[]).map(name => {
                const other = portByName(name)
                return other ? <Link key={name} className="port-chip" to={portPath(id, other.id)}>{name}</Link> : <span key={name} className="port-chip">{name}</span>
              })}</dd></div>
            ))}
          </dl>
        </section>
      )}
      {tab === 'vlans' && (
        <section className="panel">
          <div className="tbl"><table>
            <thead><tr><th className="num">VLAN</th><th>Name</th><th>How</th></tr></thead>
            <tbody>
              {port.vlans.map(v => (
                <tr key={v.id}>
                  <td className="num">{v.id}</td>
                  <td>{vlanName(v.id) || '–'}</td>
                  <td>{v.tagged ? 'Tagged' : 'Untagged'}{v.id === port.pvid ? ', native' : ''}</td>
                </tr>
              ))}
            </tbody>
          </table></div>
        </section>
      )}
      {tab === 'data' && <section className="panel"><FieldTable fields={port as unknown as Record<string, unknown>} /></section>}
      {tab === 'events' && <section className="panel"><h2 className="panel-title">Events</h2><EventLog events={portEvents} /></section>}
    </>
  )
}
