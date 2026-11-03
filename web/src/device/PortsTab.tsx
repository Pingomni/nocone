import { useQuery } from '@tanstack/react-query'
import { useMemo, useState } from 'react'
import { Sparkline } from '../charts/Sparkline'
import { PortHeatmap } from '../components/PortHeatmap'
import { TopTalkers } from '../components/TopTalkers'
import { api } from '../lib/api'
import { ago, bits, count, speed } from '../lib/format'
import type { Entity, Port, RangeResult } from '../lib/types'
import { addressType } from './address'
import { attr, AttrTable, type Column, type Filter } from './AttrTable'
import { PeriodRow } from './PeriodGraphs'
import { Subnav, useSubsection } from './Subnav'

type PortState = 'all' | 'up' | 'down' | 'off'

interface PortGraphs {
  times: number[]
  ports: Record<string, { in: (number | null)[]; out: (number | null)[] }>
}

const PAGE = 100
const stateOf = (p: Port): Exclude<PortState, 'all'> => (!p.admin_up ? 'off' : p.oper_up ? 'up' : 'down')
const STATE_LABEL = { up: 'Up', down: 'Down', off: 'Disabled' }
const share = (rate: number, p: Port) => (p.speed_bps > 0 ? `${((rate / p.speed_bps) * 100).toFixed(rate / p.speed_bps >= 0.1 ? 0 : 1)}%` : '–')

function pps(value: number) {
  if (value >= 1e6) return `${(value / 1e6).toFixed(1)} Mpps`
  if (value >= 1e3) return `${(value / 1e3).toFixed(1)} kpps`
  return `${value.toFixed(value >= 10 || value === 0 ? 0 : 1)} pps`
}

function Arrow({ dir }: { dir: 'in' | 'out' }) {
  return <i className={`dir ${dir}`} role="img" aria-label={dir === 'in' ? 'In' : 'Out'}>{dir === 'in' ? '↓' : '↑'}</i>
}

function PortName({ port, selected, onSelect }: { port: Port; selected: boolean; onSelect: (id: string) => void }) {
  return (
    <>
      <button type="button" className="link port-name" aria-pressed={selected} onClick={() => onSelect(port.id)}>{port.name || `#${port.if_index}`}</button>
      {port.alias && <span className="port-alias">{port.alias}</span>}
    </>
  )
}

function BasicTable({ ports, selected, onSelect }: { ports: Port[]; selected: string | null; onSelect: (id: string) => void }) {
  return (
    <div className="tbl">
      <table className="ports-table">
        <thead><tr><th>Port</th><th className="num">Traffic</th><th className="num">Use</th><th className="num">Packets</th><th className="num">Speed</th><th className="num">MTU</th><th>MAC address</th><th className="num">Errors</th></tr></thead>
        <tbody>
          {ports.map(p => (
            <tr key={p.id} className={`port-row ${stateOf(p)}`}>
              <td><PortName port={p} selected={selected === p.id} onSelect={onSelect} /><span className="sr-only">{STATE_LABEL[stateOf(p)]}</span></td>
              <td className="num nw"><div><Arrow dir="in" />{bits(p.in_bps)}</div><div><Arrow dir="out" />{bits(p.out_bps)}</div></td>
              <td className="num nw"><div>{share(p.in_bps, p)}</div><div>{share(p.out_bps, p)}</div></td>
              <td className="num nw"><div>{pps(p.in_pps)}</div><div>{pps(p.out_pps)}</div></td>
              <td className="num nw">{speed(p.speed_bps)}</td>
              <td className="num">{p.mtu || '–'}</td>
              <td className="mono nw">{p.mac || '–'}</td>
              <td className="num">{count(p.in_errors + p.out_errors)}</td>
            </tr>
          ))}
        </tbody>
      </table>
    </div>
  )
}

function DetailRows({ deviceId, ports, selected, onSelect, duplex }: { deviceId: string; ports: Port[]; selected: string | null; onSelect: (id: string) => void; duplex: Map<string, string> }) {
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
            <div className="port-card-name"><PortName port={p} selected={selected === p.id} onSelect={onSelect} /><span className={`port-state ${stateOf(p)}`}>{STATE_LABEL[stateOf(p)]}</span></div>
            <div className="port-card-graph">{data ? <Sparkline data={data} className="port-spark" label={`Traffic on ${p.name}, last 24 hours`} /> : <span className="dim">No graph yet</span>}</div>
            <dl className="port-card-rates">
              <div><dt><Arrow dir="in" /></dt><dd>{bits(p.in_bps)}</dd><dd className="dim">{pps(p.in_pps)}</dd></div>
              <div><dt><Arrow dir="out" /></dt><dd>{bits(p.out_bps)}</dd><dd className="dim">{pps(p.out_pps)}</dd></div>
            </dl>
            <div className="port-card-link"><div>{speed(p.speed_bps)}{mode ? ` (${mode})` : ''}</div><div className="dim">{p.mtu ? `MTU ${p.mtu}` : 'MTU unknown'}</div></div>
            <div className="port-card-mac"><div className="mono">{p.mac || 'No MAC address'}</div><div className="dim" title={p.last_change_at ? new Date(p.last_change_at).toLocaleString() : undefined}>{p.last_change_at ? `Changed ${ago(p.last_change_at)}` : 'No recent change'}</div></div>
          </article>
        )
      })}
    </div>
  )
}

const ADDRESS_COLUMNS: Column[] = [
  { label: 'Interface', keys: ['port'] },
  { label: 'Address', mono: true, text: e => attr(e, ['address']) || e.name },
  { label: 'Netmask', keys: ['netmask', 'prefix'], mono: true },
  { label: 'Type', render: e => { const type = addressType(attr(e, ['address']) || e.name); return <span className={`addr-type ${type.toLowerCase().replace(' ', '-')}`}>{type}</span> }, text: e => addressType(attr(e, ['address']) || e.name) },
]
const ADDRESS_FILTERS: Filter[] = [
  { label: 'Interface', value: e => attr(e, ['port']) },
  { label: 'Type', value: e => addressType(attr(e, ['address']) || e.name) },
]
const ARP_COLUMNS: Column[] = [
  { label: 'Address', mono: true, text: e => attr(e, ['address']) || e.name },
  { label: 'MAC address', keys: ['mac'], mono: true },
  { label: 'Interface', keys: ['port'] },
  { label: 'Type', keys: ['type'] },
]
const ARP_FILTERS: Filter[] = [{ label: 'Interface', value: e => attr(e, ['port']) }, { label: 'Type', value: e => attr(e, ['type']) }]
const FDB_COLUMNS: Column[] = [
  { label: 'MAC address', keys: ['mac'], mono: true },
  { label: 'VLAN', keys: ['vlan'] },
  { label: 'Port', keys: ['port', 'bridge_port'] },
  { label: 'Status', keys: ['status', 'type', 'state'] },
]
const FDB_FILTERS: Filter[] = [{ label: 'VLAN', value: e => attr(e, ['vlan']) }]
const NEIGHBOUR_COLUMNS: Column[] = [
  { label: 'Local port', keys: ['local_port', 'port'] },
  { label: 'Neighbour', text: e => attr(e, ['remote_name', 'device_id']) || e.name },
  { label: 'Their port', keys: ['remote_port'] },
  { label: 'Address', keys: ['remote_address', 'address'], mono: true },
  { label: 'Platform', keys: ['remote_description', 'platform', 'remote_port_description'] },
  { label: 'Chassis', keys: ['remote_chassis'], mono: true },
]
const NEIGHBOUR_FILTERS: Filter[] = [{ label: 'Local port', value: e => attr(e, ['local_port', 'port']) }]

export function PortsTab({ deviceId, ports, entities, selected, onSelect }: { deviceId: string; ports: Port[]; entities: Entity[]; selected: string | null; onSelect: (id: string | null) => void }) {
  const byKind = (kind: string) => entities.filter(e => e.kind === kind)
  const addresses = byKind('ip_address')
  const arp = byKind('arp')
  const fdb = byKind('fdb')
  const neighbours = byKind('neighbour')
  const items = [
    { key: 'basic', label: 'Basic' },
    { key: 'details', label: 'Details' },
    ...(addresses.length ? [{ key: 'addresses', label: `IP addresses (${count(addresses.length)})` }] : []),
    ...(arp.length ? [{ key: 'arp', label: `ARP (${count(arp.length)})` }] : []),
    ...(fdb.length ? [{ key: 'fdb', label: `FDB table (${count(fdb.length)})` }] : []),
    ...(neighbours.length ? [{ key: 'neighbours', label: `Neighbours (${count(neighbours.length)})` }] : []),
    { key: 'flows', label: 'Top talkers' },
  ]
  const [active, open] = useSubsection(items)
  const [filter, setFilter] = useState<PortState>('all')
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
      .filter(p => !q || [p.name, p.alias, p.mac].some(text => text?.toLowerCase().includes(q)))
  }, [ports, filter, query])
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
  const selectedPort = ports.find(p => p.id === selected)
  const choose = (id: string) => onSelect(selected === id ? null : id)
  const isPorts = active === 'basic' || active === 'details'
  return (
    <>
      <Subnav label="Port sections" items={items} active={active} onOpen={open} />
      {selectedPort && isPorts && (
        <section className="period-row port-detail">
          <button type="button" className="btn small port-detail-close" onClick={() => onSelect(null)}>Close</button>
          <PeriodRow title={`Port ${selectedPort.name || `#${selectedPort.if_index}`}`} path={`/devices/${deviceId}/metrics?kind=traffic&port=${selectedPort.id}`} fmt={bits} area note={selectedPort.alias} />
        </section>
      )}
      {isPorts && (
        <>
          {active === 'basic' && <div className="grid" style={{ marginBottom: 14 }}><PortHeatmap ports={ports} onSelect={onSelect} /></div>}
          <section className="panel">
            <div className="filter-bar">
              <div className="segmented" role="group" aria-label="Show ports">
                {(['all', 'up', 'down', 'off'] as const).map(state => (
                  <button type="button" key={state} aria-pressed={filter === state} onClick={() => { setFilter(state); setLimit(PAGE) }}>{state === 'all' ? 'All' : STATE_LABEL[state]} <span>{count(counts[state])}</span></button>
                ))}
              </div>
              <input className="input compact filter-search" type="search" aria-label="Search by name, description or MAC address" placeholder="Name, description or MAC" value={query} onChange={e => { setQuery(e.target.value); setLimit(PAGE) }} />
            </div>
            {shown.length === 0
              ? <p className="dim">{ports.length ? 'No ports match that.' : 'No ports found yet.'}</p>
              : active === 'basic'
                ? <BasicTable ports={shown.slice(0, limit)} selected={selected} onSelect={choose} />
                : <DetailRows deviceId={deviceId} ports={shown.slice(0, limit)} selected={selected} onSelect={choose} duplex={duplex} />}
            {shown.length > limit && <button type="button" className="btn small" style={{ marginTop: 10 }} onClick={() => setLimit(limit + PAGE)}>Show more</button>}
          </section>
        </>
      )}
      {active === 'addresses' && <section className="panel"><AttrTable items={addresses} columns={ADDRESS_COLUMNS} filters={ADDRESS_FILTERS} empty="No addresses found." searchLabel="Search addresses" /></section>}
      {active === 'arp' && <section className="panel"><AttrTable items={arp} columns={ARP_COLUMNS} filters={ARP_FILTERS} empty="No entries found." searchLabel="Search addresses or MACs" /></section>}
      {active === 'fdb' && <section className="panel"><AttrTable items={fdb} columns={FDB_COLUMNS} filters={FDB_FILTERS} empty="No entries found." searchLabel="Search MAC addresses" /></section>}
      {active === 'neighbours' && <section className="panel"><AttrTable items={neighbours} columns={NEIGHBOUR_COLUMNS} filters={NEIGHBOUR_FILTERS} empty="No neighbours found." searchLabel="Search neighbours" /></section>}
      {active === 'flows' && <div className="grid"><TopTalkersOrEmpty deviceId={deviceId} /></div>}
    </>
  )
}

function TopTalkersOrEmpty({ deviceId }: { deviceId: string }) {
  return <TopTalkers deviceId={deviceId} showEmpty />
}
