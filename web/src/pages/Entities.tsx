import { useQuery } from '@tanstack/react-query'
import { useMemo, useState } from 'react'
import type { Range } from '../charts/RangeSelect'
import { UPlotChart } from '../charts/UPlotChart'
import { Card, Meter, Status } from '../components/ui'
import { api } from '../lib/api'
import type { Entity, RangeResult } from '../lib/types'

// Tabs group the kinds of things profiles collect. Kinds not listed fall under Other.
export const GROUPS: { label: string; kinds: string[] }[] = [
  { label: 'Health', kinds: ['processor', 'memory', 'storage', 'sensor', 'status', 'power', 'load', 'diskio', 'printer_supply'] },
  { label: 'Network', kinds: ['ip_address', 'arp', 'vlan', 'fdb', 'stp', 'neighbour', 'port_duplex', 'port_stack', 'qos_class'] },
  { label: 'Routing', kinds: ['routing', 'bgp_peer', 'bgp_prefixes', 'ospf_neighbour', 'ospf_interface', 'eigrp_peer', 'vrf', 'pseudowire', 'bfd', 'sla', 'sessions', 'cef', 'vpn_tunnel', 'mpls_tunnel'] },
  { label: 'Wireless', kinds: ['wireless_ap', 'radio', 'wireless_link', 'wireless_client'] },
  { label: 'Load balancing', kinds: ['lb_virtual', 'lb_traffic', 'lb_pool', 'lb_member'] },
  { label: 'Inventory', kinds: ['inventory', 'hr_device', 'virtual_machine', 'package', 'app_version', 'runtime'] },
]

export const KIND_LABEL: Record<string, string> = {
  processor: 'Processors', memory: 'Memory', storage: 'Storage', sensor: 'Sensors', status: 'Status', power: 'Power', load: 'Load', diskio: 'Disk I/O',
  printer_supply: 'Printer supplies', ip_address: 'IP addresses', arp: 'ARP table', vlan: 'VLANs', fdb: 'MAC addresses', stp: 'Spanning tree', neighbour: 'Neighbours',
  wireless_client: 'Wireless clients', routing: 'Routing table', bgp_prefixes: 'BGP prefixes', bgp_peer: 'BGP peers', ospf_neighbour: 'OSPF neighbours', ospf_interface: 'OSPF interfaces', eigrp_peer: 'EIGRP peers', vrf: 'VRFs',
  pseudowire: 'Pseudowires', bfd: 'BFD sessions', sla: 'SLA probes', sessions: 'Sessions', inventory: 'Hardware', hr_device: 'Devices in this computer', process: 'Processes', package: 'Installed software', app_version: 'Application versions', runtime: 'Languages and runtimes', virtual_machine: 'Virtual machines', service: 'Services',
  vpn_tunnel: 'VPN tunnels', mpls_tunnel: 'MPLS tunnels', cef: 'Forwarding', qos_class: 'QoS classes', wireless_ap: 'Access points', radio: 'Radios', wireless_link: 'Wireless links',
  lb_virtual: 'Virtual servers', lb_traffic: 'Virtual server traffic', lb_pool: 'Pools', lb_member: 'Pool members', port_duplex: 'Port duplex', port_stack: 'Port stacks',
}

const humanize = (key: string) => (key.charAt(0).toUpperCase() + key.slice(1)).replaceAll('_', ' ')

function formatValue(e: Entity): string {
  if (e.value == null) return '–'
  const digits = Math.abs(e.value) >= 100 || Number.isInteger(e.value) ? 0 : 1
  const number = e.value.toLocaleString('en-US', { maximumFractionDigits: digits })
  return e.unit === '%' ? `${number}%` : e.unit ? `${number} ${e.unit}` : number
}

function EntityTable({ items, selected, onSelect }: { items: Entity[]; selected: string | null; onSelect: (e: Entity) => void }) {
  const attrKeys = useMemo(() => {
    const keys = new Set<string>()
    items.forEach(item => Object.keys(item.attrs ?? {}).forEach(k => keys.add(k)))
    keys.delete('total')
    return [...keys].sort().slice(0, 6)
  }, [items])
  const hasValue = items.some(i => i.value != null)
  const hasState = items.some(i => i.state)
  return (
    <div className="tbl">
      <table>
        <thead><tr><th>Name</th>{hasState && <th>State</th>}{hasValue && <th className="num">Value</th>}{hasValue && <th />}{attrKeys.map(k => <th key={k}>{humanize(k)}</th>)}</tr></thead>
        <tbody>
          {items.map(e => (
            <tr key={e.id}>
              <td>{e.value != null ? <button className="link" aria-pressed={selected === e.id} onClick={() => onSelect(e)}>{e.name}</button> : e.name}</td>
              {hasState && <td>{e.state === 'ok' ? <Status kind="good">{e.state_text || 'OK'}</Status> : e.state === 'warning' ? <Status kind="warning">{e.state_text}</Status> : e.state === 'critical' ? <Status kind="critical">{e.state_text}</Status> : <span className="dim">{e.state_text || '–'}</span>}</td>}
              {hasValue && <td className="num nw">{formatValue(e)}</td>}
              {hasValue && <td style={{ width: 110 }}>{e.unit === '%' && e.value != null && <Meter percent={e.value} />}</td>}
              {attrKeys.map(k => <td key={k} className="dim">{e.attrs?.[k] || '–'}</td>)}
            </tr>
          ))}
        </tbody>
      </table>
    </div>
  )
}

export function EntityTabs({ deviceId, range, only, exclude, excludeKinds }: { deviceId: string; range: Range; only?: string[]; exclude?: string[]; excludeKinds?: string[] }) {
  const entities = useQuery({ queryKey: ['device-entities', deviceId], queryFn: () => api.get<Entity[]>(`/devices/${deviceId}/entities`), refetchInterval: 30_000 })
  const [chosen, setChosen] = useState<string | null>(null)
  const [selected, setSelected] = useState<Entity | null>(null)
  const graph = useQuery({
    queryKey: ['entity-graph', deviceId, selected?.id, range],
    queryFn: () => api.get<RangeResult>(`/devices/${deviceId}/metrics?kind=entity&entity=${selected?.id}&range=${range}`),
    enabled: !!selected,
    refetchInterval: 60_000,
  })
  const list = useMemo(() => (entities.data ?? []).filter(e => !excludeKinds?.includes(e.kind)), [entities.data, excludeKinds])
  const groups = useMemo(() => {
    const known = new Set(GROUPS.flatMap(g => g.kinds))
    const all = [...GROUPS, { label: 'Other', kinds: [...new Set(list.map(e => e.kind))].filter(k => !known.has(k)) }]
    return all
      .filter(g => (!only || only.includes(g.label)) && !exclude?.includes(g.label))
      .map(g => ({ ...g, count: list.filter(e => g.kinds.includes(e.kind)).length }))
      .filter(g => g.count > 0)
  }, [list, only, exclude])
  if (entities.isPending || groups.length === 0) return null
  const active = groups.find(g => g.label === chosen) ?? groups[0]
  return (
    <Card className="s12" title="Device data" note="Collected using this device's profile">
      <div className="subtabs" role="group" aria-label="Data sections" hidden={groups.length < 2}>
        {groups.map(g => <button key={g.label} aria-pressed={g.label === active.label} onClick={() => setChosen(g.label)}>{g.label} ({g.count})</button>)}
      </div>
      {selected && (
        <div className="entity-group">
          <div className="card-head"><h2>{selected.name}</h2><button className="btn small" onClick={() => setSelected(null)}>Close</button></div>
          <div className="chart small"><UPlotChart data={graph.data} colors={['--series-1']} fmt={v => `${v.toLocaleString('en-US', { maximumFractionDigits: 1 })}${selected.unit ? ` ${selected.unit}` : ''}`} area label={`${selected.name} over time`} history={{ src: `/devices/${deviceId}/metrics?kind=entity&entity=${selected.id}`, unit: 'value', suffix: selected.unit ?? '', area: true }} /></div>
        </div>
      )}
      {active.kinds.map(kind => {
        const items = list.filter(e => e.kind === kind)
        if (items.length === 0) return null
        return (
          <div className="entity-group" key={kind}>
            <h3>{KIND_LABEL[kind] ?? humanize(kind)} <span className="dim">({items.length})</span></h3>
            <EntityTable items={items} selected={selected?.id ?? null} onSelect={setSelected} />
          </div>
        )
      })}
    </Card>
  )
}
