import { ArrowDownUp, ChartLine, ChartNoAxesColumn, Globe, LayoutGrid, Network, Rows3, Share2, Table2, Thermometer, Unplug, Waypoints } from 'lucide-react'
import { Status } from '../components/ui'
import { SensorHistory } from './PortSensors'
import { EVENT_STATUS } from './ReadingLimits'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { lazy, Suspense, useMemo, useState } from 'react'
import { Link, useNavigate } from 'react-router-dom'
import { Sparkline } from '../charts/Sparkline'
import { DataTable } from '../components/DataTable'
import { PortHeatmap } from '../components/PortHeatmap'
import { TopTalkers } from '../components/TopTalkers'
import { api } from '../lib/api'
import { ago, bits, count, speed } from '../lib/format'
import { isPhysical, packetRate as pps, portKind, PORT_KIND_LABEL, portPath, portState as stateOf, portTypeName, PORT_STATE_LABEL as STATE_LABEL, type PortKind } from '../lib/ports'
import type { DeletedPort, Device, Entity, Port, RangeResult } from '../lib/types'
import { addressType } from './address'
import { attr, AttrTable, type Column, type Filter } from './AttrTable'
import { valueText } from './health'
import { PortGraphGrid } from './PortGraphGrid'
import { Subnav, useSubsection } from './Subnav'

const PortMap = lazy(() => import('./PortMap'))

type PortState = 'all' | 'up' | 'down' | 'off'

interface PortGraphs {
  times: number[]
  ports: Record<string, { in: (number | null)[]; out: (number | null)[] }>
}

const PAGE = 100
const share = (rate: number, p: Port) => (p.speed_bps > 0 ? `${((rate / p.speed_bps) * 100).toFixed(rate / p.speed_bps >= 0.1 ? 0 : 1)}%` : '–')

function Arrow({ dir }: { dir: 'in' | 'out' }) {
  return <i className={`dir ${dir}`} role="img" aria-label={dir === 'in' ? 'In' : 'Out'}>{dir === 'in' ? '↓' : '↑'}</i>
}

function PortName({ deviceId, port }: { deviceId: string; port: Port }) {
  return (
    <>
      <Link className="link port-name" to={portPath(deviceId, port.id)}>{port.name || `#${port.if_index}`}</Link>
      {port.alias && <span className="port-alias">{port.alias}</span>}
    </>
  )
}

function BasicTable({ deviceId, ports }: { deviceId: string; ports: Port[] }) {
  return (
    <div className="ports-table">
      <DataTable id="device-ports" exportName="ports" defaultSize={250} rows={ports} rowKey={p => p.id} rowClass={p => `port-row ${stateOf(p)}`} columns={[
        { key: 'port', label: 'Port', fixed: true, value: p => p.name || `#${p.if_index}`, render: p => <><PortName deviceId={deviceId} port={p} /><span className="sr-only">{STATE_LABEL[stateOf(p)]}</span></> },
        { key: 'alias', label: 'Description', hidden: true, value: p => p.alias },
        { key: 'traffic', label: 'Traffic', num: true, nowrap: true, value: p => Math.max(p.in_bps, p.out_bps), render: p => <><div><Arrow dir="in" />{bits(p.in_bps)}</div><div><Arrow dir="out" />{bits(p.out_bps)}</div></> },
        { key: 'use', label: 'Use', num: true, nowrap: true, value: p => (p.speed_bps > 0 ? Math.max(p.in_bps, p.out_bps) / p.speed_bps : null), render: p => <><div>{share(p.in_bps, p)}</div><div>{share(p.out_bps, p)}</div></> },
        { key: 'packets', label: 'Packets', num: true, nowrap: true, value: p => Math.max(p.in_pps, p.out_pps), render: p => <><div>{pps(p.in_pps)}</div><div>{pps(p.out_pps)}</div></> },
        { key: 'speed', label: 'Speed', num: true, nowrap: true, value: p => p.speed_bps, render: p => <><div>{speed(p.speed_bps)}</div>{p.duplex && <div className="dim">{p.duplex}</div>}</> },
        { key: 'type', label: 'Type', nowrap: true, value: p => portTypeName(p), render: p => <><div>{portTypeName(p)}</div>{p.mtu > 0 && <div className="dim">MTU {p.mtu}</div>}</> },
        { key: 'vlan', label: 'VLAN', num: true, nowrap: true, value: p => (p.pvid > 0 ? p.pvid : null), render: p => <><div>{p.pvid > 0 ? p.pvid : '–'}</div>{p.trunk && <div className="dim">Trunk</div>}</> },
        { key: 'mac', label: 'MAC', nowrap: true, className: 'mono', value: p => p.mac },
        { key: 'errors', label: 'Errors', num: true, value: p => p.in_errors + p.out_errors, render: p => <span className={p.in_errors + p.out_errors > 0 ? 'hero-bad' : undefined}>{count(p.in_errors + p.out_errors)}</span> },
        { key: 'discards', label: 'Discards', num: true, value: p => p.in_discards + p.out_discards, render: p => <span className={p.in_discards + p.out_discards > 0 ? 'hero-warn' : undefined}>{count(p.in_discards + p.out_discards)}</span> },
      ]} />
    </div>
  )
}

function DetailRows({ deviceId, ports, duplex }: { deviceId: string; ports: Port[]; duplex: Map<string, string> }) {
  // One request covers every port's small graph.
  const graphs = useQuery({ queryKey: ['port-graphs', deviceId], queryFn: () => api.get<PortGraphs>(`/devices/${deviceId}/ports/graphs?range=24h`), refetchInterval: 120_000 })
  return (
    <div className="port-details">
      {ports.map(p => {
        const series = graphs.data?.ports[p.id]
        const data: RangeResult | undefined = series && graphs.data ? { times: graphs.data.times, series: [{ name: 'In', values: series.in }, { name: 'Out', values: series.out }] } : undefined
        const mode = duplex.get(p.name)
        return (
          <article key={p.id} className={`port-card ${stateOf(p)}`}>
            <div className="port-card-name"><PortName deviceId={deviceId} port={p} /><span className={`port-state ${stateOf(p)}`}>{STATE_LABEL[stateOf(p)]}</span></div>
            <div className="port-card-graph">{data ? <Sparkline data={data} className="port-spark" label={`Traffic on ${p.name}, last 24 hours`} /> : <span className="dim">No graph yet</span>}</div>
            <dl className="port-card-rates">
              <div><dt><Arrow dir="in" /></dt><dd>{bits(p.in_bps)}</dd><dd className="dim">{pps(p.in_pps)}</dd></div>
              <div><dt><Arrow dir="out" /></dt><dd>{bits(p.out_bps)}</dd><dd className="dim">{pps(p.out_pps)}</dd></div>
            </dl>
            <div className="port-card-link"><div>{speed(p.speed_bps)}{(p.duplex || mode) ? ` (${p.duplex || mode})` : ''}</div><div className="dim">{portTypeName(p)}{p.mtu ? `, MTU ${p.mtu}` : ''}{p.pvid > 0 ? `, VLAN ${p.pvid}` : ''}{p.trunk ? ', trunk' : ''}</div></div>
            <div className="port-card-mac"><div className="mono">{p.mac || 'No MAC address'}</div><div className="dim" title={p.last_change_at ? new Date(p.last_change_at).toLocaleString() : undefined}>{p.last_change_at ? `Changed ${ago(p.last_change_at)}` : 'No recent change'}</div></div>
          </article>
        )
      })}
    </div>
  )
}

export const ADDRESS_COLUMNS: Column[] = [
  { label: 'Interface', keys: ['port'] },
  { label: 'Address', mono: true, text: e => attr(e, ['address']) || e.name },
  { label: 'Netmask', keys: ['netmask', 'prefix'], mono: true },
  { label: 'Type', render: e => { const type = addressType(attr(e, ['address']) || e.name); return <span className={`addr-type ${type.toLowerCase().replace(' ', '-')}`}>{type}</span> }, text: e => addressType(attr(e, ['address']) || e.name) },
]
const ADDRESS_FILTERS: Filter[] = [
  { label: 'Interface', value: e => attr(e, ['port']) },
  { label: 'Type', value: e => addressType(attr(e, ['address']) || e.name) },
]
export const ARP_COLUMNS: Column[] = [
  { label: 'Address', mono: true, text: e => attr(e, ['address']) || e.name },
  { label: 'MAC address', keys: ['mac'], mono: true },
  { label: 'Interface', keys: ['port'] },
  { label: 'Type', keys: ['type'] },
]
const ARP_FILTERS: Filter[] = [{ label: 'Interface', value: e => attr(e, ['port']) }, { label: 'Type', value: e => attr(e, ['type']) }]
export const FDB_COLUMNS: Column[] = [
  { label: 'MAC address', keys: ['mac'], mono: true },
  { label: 'VLAN', keys: ['vlan'] },
  { label: 'Port', keys: ['port', 'bridge_port'] },
  { label: 'Status', keys: ['status', 'type', 'state'] },
]
const FDB_FILTERS: Filter[] = [{ label: 'VLAN', value: e => attr(e, ['vlan']) }]
// Every sensor on a port, with how it stands and a way to its history. A port's own page draws them.
const sensorColumns = (deviceId: string): Column[] => [
  { label: 'Port', keys: ['port'] },
  { label: 'Sensor', text: e => e.name },
  { label: 'Now', render: e => (e.value == null ? '–' : valueText(e.value, e.unit)), text: e => String(e.value ?? '') },
  { label: 'Status', render: e => { const status = EVENT_STATUS[e.event]; return status ? <Status kind={status.kind}>{status.label}</Status> : '–' }, text: e => e.event ?? '' },
  { label: 'History', render: e => (e.value == null ? '' : <SensorHistory deviceId={deviceId} sensor={e} />), text: () => '' },
]

export const NEIGHBOUR_COLUMNS: Column[] = [
  { label: 'Local port', keys: ['local_port', 'port'] },
  { label: 'Neighbour', text: e => attr(e, ['remote_name', 'device_id']) || e.name },
  { label: 'Their port', keys: ['remote_port'] },
  { label: 'Address', keys: ['remote_address', 'address'], mono: true },
  { label: 'Platform', keys: ['remote_description', 'platform', 'remote_port_description'] },
  { label: 'Chassis', keys: ['remote_chassis'], mono: true },
]
const NEIGHBOUR_FILTERS: Filter[] = [{ label: 'Local port', value: e => attr(e, ['local_port', 'port']) }]

function RemovedPorts({ deviceId, list, canWrite }: { deviceId: string; list: DeletedPort[]; canWrite: boolean }) {
  const queryClient = useQueryClient()
  const [query, setQuery] = useState('')
  const forget = useMutation({
    mutationFn: (id: string) => api.delete(`/devices/${deviceId}/ports/deleted/${id}`),
    onSuccess: () => queryClient.invalidateQueries({ queryKey: ['deleted-ports', deviceId] }),
  })
  const q = query.trim().toLowerCase()
  const shown = list.filter(p => !q || [p.name, p.alias, p.mac].some(text => text.toLowerCase().includes(q)))
  return (
    <section className="panel">
      <p className="dim" style={{ marginTop: 0 }}>Ports that have gone from this device. A port that comes back under the same name carries on with its history. They're listed for 90 days, and graphs last as long as the metric store keeps them.</p>
      {forget.isError && <div className="notice" role="alert">{forget.error.message}</div>}
      <div className="filter-bar">
        <input className="input compact filter-search" type="search" aria-label="Search removed ports" placeholder="Name, description or MAC" value={query} onChange={e => setQuery(e.target.value)} />
        <span className="dim filter-count" role="status">{shown.length === list.length ? count(list.length) : `${count(shown.length)} of ${count(list.length)}`}</span>
      </div>
      {shown.length === 0 ? <p className="dim">{list.length ? 'Nothing matches that.' : 'No ports have gone from this device.'}</p> : (
        <div className="tbl">
          <table>
            <thead><tr><th>Port</th><th>Kind</th><th className="num">Speed</th><th>MAC address</th><th>Removed</th>{canWrite && <th />}</tr></thead>
            <tbody>
              {shown.slice(0, 500).map(p => (
                <tr key={p.id}>
                  <td><Link className="port-name" to={portPath(deviceId, p.id)}>{p.name || `#${p.if_index}`}</Link>{p.alias && <span className="port-alias">{p.alias}</span>}</td>
                  <td>{isPhysical(p) ? 'Physical' : 'Virtual'}</td>
                  <td className="num nw">{speed(p.speed_bps)}</td>
                  <td className="mono nw">{p.mac || '–'}</td>
                  <td className="nw" title={new Date(p.deleted_at).toLocaleString()}>{ago(p.deleted_at)}</td>
                  {canWrite && <td className="table-actions"><button type="button" className="btn small" disabled={forget.isPending} onClick={() => forget.mutate(p.id)}>Forget</button></td>}
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}
    </section>
  )
}

export function PortsTab({ deviceId, device: deviceRecord, ports, entities, canWrite }: { deviceId: string; device: Device; ports: Port[]; entities: Entity[]; canWrite: boolean }) {
  const navigate = useNavigate()
  const removed = useQuery({ queryKey: ['deleted-ports', deviceId], queryFn: () => api.get<DeletedPort[]>(`/devices/${deviceId}/ports/deleted`), refetchInterval: 60_000 })
  const byKind = (kind: string) => entities.filter(e => e.kind === kind)
  const addresses = byKind('ip_address')
  const arp = byKind('arp')
  const fdb = byKind('fdb')
  const neighbours = byKind('neighbour')
  const isIPv6 = (e: Entity) => (attr(e, ['address']) || e.name).includes(':')
  const ipv4 = addresses.filter(e => !isIPv6(e))
  const ipv6 = addresses.filter(isIPv6)
  const sensors = byKind('sensor').filter(e => attr(e, ['port']))
  const items = [
    { key: 'basic', label: 'Basic', icon: Rows3 },
    { key: 'details', label: 'Details', icon: ChartNoAxesColumn },
    ...(ipv4.length ? [{ key: 'ipv4', icon: Globe, label: `IPv4 addresses (${count(ipv4.length)})` }] : []),
    ...(ipv6.length ? [{ key: 'ipv6', icon: Globe, label: `IPv6 addresses (${count(ipv6.length)})` }] : []),
    ...(arp.length ? [{ key: 'arp', icon: Waypoints, label: `ARP (${count(arp.length)})` }] : []),
    ...(fdb.length ? [{ key: 'fdb', icon: Table2, label: `FDB table (${count(fdb.length)})` }] : []),
    ...(sensors.length ? [{ key: 'sensors', icon: Thermometer, label: `Sensors (${count(sensors.length)})` }] : []),
    ...(neighbours.length ? [{ key: 'neighbours', icon: Network, label: `Neighbours (${count(neighbours.length)})` }, { key: 'map', icon: Share2, label: 'Map' }] : []),
    { key: 'graphs', icon: ChartLine, label: 'Graphs' },
    { key: 'minigraphs', icon: LayoutGrid, label: 'Minigraphs' },
    { key: 'flows', label: 'Top talkers', icon: ArrowDownUp },
    ...(removed.data?.length ? [{ key: 'removed', icon: Unplug, label: `Removed (${count(removed.data.length)})` }] : []),
  ]
  const [active, open] = useSubsection(items)
  const [filter, setFilter] = useState<PortState>('all')
  const [kind, setKind] = useState<'all' | PortKind>('all')
  const [query, setQuery] = useState('')
  const [limit, setLimit] = useState(PAGE)
  const counts = useMemo(() => ({
    all: ports.length,
    up: ports.filter(p => stateOf(p) === 'up').length,
    down: ports.filter(p => stateOf(p) === 'down').length,
    off: ports.filter(p => stateOf(p) === 'off').length,
  }), [ports])
  const shown = useMemo(() => {
    const q = query.trim().toLowerCase()
    return [...ports]
      .sort((a, b) => a.if_index - b.if_index)
      .filter(p => filter === 'all' || stateOf(p) === filter)
      .filter(p => kind === 'all' || portKind(p) === kind)
      .filter(p => !q || [p.name, p.alias, p.mac].some(text => text?.toLowerCase().includes(q)))
  }, [ports, filter, kind, query])
  const duplex = useMemo(() => {
    const out = new Map<string, string>()
    for (const e of byKind('port_duplex')) {
      const name = attr(e, ['port']) || e.name
      const mode = (attr(e, ['duplex', 'mode']) || e.state_text).toLowerCase()
      if (name && mode && !mode.includes('unknown')) out.set(name, mode.replace(/duplex/g, '').replace(/[^a-z]/g, ''))
    }
    return out
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [entities])
  const isPorts = active === 'basic' || active === 'details'
  return (
    <>
      <Subnav label="Port sections" items={items} active={active} onOpen={open} />
      {isPorts && (
        <>
          {active === 'basic' && <div className="grid" style={{ marginBottom: 14 }}><PortHeatmap ports={ports} onSelect={id => navigate(portPath(deviceId, id))} /></div>}
          <section className="panel">
            <div className="filter-bar">
              <div className="segmented" role="group" aria-label="Show ports">
                {(['all', 'up', 'down', 'off'] as const).map(state => (
                  <button type="button" key={state} aria-pressed={filter === state} onClick={() => { setFilter(state); setLimit(PAGE) }}>{state === 'all' ? 'All' : STATE_LABEL[state]} <span>{count(counts[state])}</span></button>
                ))}
              </div>
              <div className="segmented" role="group" aria-label="Kind of port">
                {(['all', 'physical', 'vlan', 'sub', 'virtual'] as const).filter(k => k === 'all' || ports.some(p => portKind(p) === k)).map(k => <button type="button" key={k} aria-pressed={kind === k} onClick={() => { setKind(k); setLimit(PAGE) }}>{k === 'all' ? 'Any' : PORT_KIND_LABEL[k]} <small>{count(k === 'all' ? ports.length : ports.filter(p => portKind(p) === k).length)}</small></button>)}
              </div>
              <input className="input compact filter-search" type="search" aria-label="Search by name, description or MAC address" placeholder="Name, description or MAC" value={query} onChange={e => { setQuery(e.target.value); setLimit(PAGE) }} />
            </div>
            {shown.length === 0
              ? <p className="dim">{ports.length ? 'No ports match that.' : 'No ports found yet.'}</p>
              : active === 'basic'
                ? <BasicTable deviceId={deviceId} ports={shown} />
                : <DetailRows deviceId={deviceId} ports={shown.slice(0, limit)} duplex={duplex} />}
            {active !== 'basic' && shown.length > limit && <button type="button" className="btn small" style={{ marginTop: 10 }} onClick={() => setLimit(limit + PAGE)}>Show more</button>}
          </section>
        </>
      )}
      {active === 'ipv4' && <section className="panel"><AttrTable items={ipv4} columns={ADDRESS_COLUMNS} filters={ADDRESS_FILTERS} empty="No addresses found." searchLabel="Search addresses" /></section>}
      {active === 'ipv6' && <section className="panel"><AttrTable items={ipv6} columns={ADDRESS_COLUMNS} filters={ADDRESS_FILTERS} empty="No addresses found." searchLabel="Search addresses" /></section>}
      {active === 'arp' && <section className="panel"><AttrTable items={arp} columns={ARP_COLUMNS} filters={ARP_FILTERS} empty="No entries found." searchLabel="Search addresses or MACs" /></section>}
      {active === 'fdb' && <section className="panel"><AttrTable items={fdb} columns={FDB_COLUMNS} filters={FDB_FILTERS} empty="No entries found." searchLabel="Search MAC addresses" /></section>}
      {active === 'neighbours' && <section className="panel"><AttrTable items={neighbours} columns={NEIGHBOUR_COLUMNS} filters={NEIGHBOUR_FILTERS} empty="No neighbours found." searchLabel="Search neighbours" /></section>}
      {active === 'sensors' && <section className="panel"><AttrTable items={sensors} columns={sensorColumns(deviceId)} empty="No sensors." searchLabel="Search sensors" /></section>}
      {active === 'map' && <section className="panel"><Suspense fallback={<p role="status" className="loading">Loading…</p>}><PortMap device={deviceRecord} neighbours={neighbours} /></Suspense></section>}
      {(active === 'graphs' || active === 'minigraphs') && <PortGraphGrid deviceId={deviceId} ports={ports} mini={active === 'minigraphs'} />}
      {active === 'removed' && <RemovedPorts deviceId={deviceId} list={removed.data ?? []} canWrite={canWrite} />}
      {active === 'flows' && <div className="grid"><TopTalkersOrEmpty deviceId={deviceId} /></div>}
    </>
  )
}

function TopTalkersOrEmpty({ deviceId }: { deviceId: string }) {
  return <TopTalkers deviceId={deviceId} showEmpty />
}
