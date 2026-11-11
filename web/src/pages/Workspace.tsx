import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { ArrowRight, Download, ListFilter, Plus } from 'lucide-react'
import { useMemo, useState, type ReactNode } from 'react'
import { Link } from 'react-router-dom'
import { Drawer } from '../components/Drawer'
import { Status } from '../components/ui'
import { csvRow } from '../lib/csv'
import { api } from '../lib/api'
import { ago, bits, count } from '../lib/format'
import { terms } from '../lib/profile'
import { deviceName, type Device, type DeviceGroup, type Port } from '../lib/types'
import { brandName } from '../lib/brand'

interface WsHost { address: string; name: string; mac: string; device_id: string; device_name: string; port: string; port_id: string; port_up: boolean | null; vlan: string; last_seen: string | null }
interface WsDevice { id: string; name: string; host: string; status: string; why: string[]; assigned: boolean; problems: number }
interface WsPort { id: string; device_id: string; device_name: string; name: string; alias: string; admin_up: boolean; oper_up: boolean; trunk: boolean; pvid: number; vlans: number[]; in_bps: number; out_bps: number; speed_bps: number; why: string[]; assigned: boolean }
interface WsVLAN { id: string; number: number; name: string; access: number; trunks: number; devices: number }
interface WsProblem { id: string; device_id: string; device_name: string; severity: 'warning' | 'serious' | 'critical'; title: string; opened_at: string | null }
export interface Workspace { subnets: string[]; hosts: WsHost[]; more_hosts: boolean; devices: WsDevice[]; ports: WsPort[]; vlans: WsVLAN[]; problems: WsProblem[] }

const WHY: Record<string, string> = {
  assigned: 'Added by hand',
  description: 'Description names it',
  host: 'Its IPs plug in here',
  vlan: 'Carries its VLAN',
  address: 'Has one of its IPs',
  port: 'A port was added',
  group: 'In an included group',
  pattern: 'Matches a pattern',
}

type Tab = 'overview' | 'devices' | 'ports' | 'vlans' | 'addresses'

const deviceUp = (d: WsDevice) => d.status === 'up'
const portWatched = (p: WsPort) => p.admin_up
const portDown = (p: WsPort) => p.admin_up && !p.oper_up

/** The workspace of one customer or project: what it uses, how it connects, and what's wrong. */
export function ClientWorkspace({ id, name, canWrite, addresses }: { id: string; name: string; canWrite: boolean; addresses: ReactNode }) {
  const [tab, setTab] = useState<Tab>('overview')
  const [adding, setAdding] = useState(false)
  const [ruling, setRuling] = useState(false)
  const ws = useQuery({ queryKey: ['ipam', 'workspace', id], queryFn: () => api.get<Workspace>(`/ipam/clients/${id}/workspace`), refetchInterval: 60_000 })
  const queryClient = useQueryClient()
  const take = useMutation({
    mutationFn: ({ kind, target }: { kind: 'device' | 'port'; target: string }) => api.delete(`/ipam/clients/${id}/${kind}s/${target}`),
    onSuccess: () => queryClient.invalidateQueries({ queryKey: ['ipam', 'workspace', id] }),
  })
  if (ws.isPending) return <p role="status" className="loading">Loading…</p>
  if (ws.isError) return <div className="notice" role="alert">{ws.error.message}</div>
  const w = ws.data
  const TABS: [Tab, string, number | null][] = [
    ['overview', 'Overview', null],
    ['devices', 'Devices', w.devices.length],
    ['ports', 'Ports', w.ports.length],
    ['vlans', 'VLANs', w.vlans.length],
    ['addresses', 'IPs and subnets', w.hosts.length],
  ]
  return (
    <>
      <div className="ws-bar">
        <div className="subtabs" role="group" aria-label={`${terms().one} sections`}>
          {TABS.map(([key, label, n]) => <button key={key} type="button" aria-pressed={tab === key} onClick={() => setTab(key)}>{label}{n !== null && <span className="ws-n">{count(n)}</span>}</button>)}
        </div>
        <div className="ws-actions">
          {tab !== 'addresses' && <button type="button" className="btn" onClick={() => exportTab(tab, w, name)}><Download size={14} aria-hidden="true" /> CSV</button>}
          {canWrite && <button type="button" className="btn" onClick={() => setRuling(true)}><ListFilter size={14} aria-hidden="true" /> Rules</button>}
          {canWrite && <button type="button" className="btn" onClick={() => setAdding(true)}><Plus size={14} aria-hidden="true" /> Add devices or ports</button>}
        </div>
      </div>
      {take.isError && <div className="flash" role="alert">{take.error.message}</div>}
      {tab === 'overview' && <Overview w={w} name={name} onTab={setTab} />}
      {tab === 'devices' && <Devices w={w} canWrite={canWrite} onRemove={target => take.mutate({ kind: 'device', target })} />}
      {tab === 'ports' && <Ports w={w} canWrite={canWrite} onRemove={target => take.mutate({ kind: 'port', target })} />}
      {tab === 'vlans' && <VLANs w={w} />}
      {tab === 'addresses' && addresses}
      {adding && <AddMembers id={id} name={name} w={w} onClose={() => setAdding(false)} />}
      {ruling && <RulesDrawer id={id} name={name} onClose={() => setRuling(false)} />}
    </>
  )
}

function Overview({ w, name, onTab }: { w: Workspace; name: string; onTab: (t: Tab) => void }) {
  const down = w.devices.filter(d => !deviceUp(d))
  const watched = w.ports.filter(portWatched)
  const portsDown = watched.filter(portDown)
  const inBps = w.ports.filter(p => p.why.some(y => y !== 'vlan' || !p.trunk)).reduce((sum, p) => sum + p.in_bps, 0)
  const outBps = w.ports.filter(p => p.why.some(y => y !== 'vlan' || !p.trunk)).reduce((sum, p) => sum + p.out_bps, 0)
  const placed = w.hosts.filter(h => h.port)
  return (
    <>
      <div className="ws-tiles">
        <Fact label="Devices" value={w.devices.length ? `${count(w.devices.length - down.length)} of ${count(w.devices.length)} up` : 'None yet'} bad={down.length > 0} onClick={() => onTab('devices')} />
        <Fact label="Ports" value={watched.length ? `${count(watched.length - portsDown.length)} of ${count(watched.length)} up` : 'None yet'} bad={portsDown.length > 0} onClick={() => onTab('ports')} />
        <Fact label="Open problems" value={count(w.problems.length)} bad={w.problems.length > 0} />
        <Fact label="Traffic now" value={`${bits(inBps)} in`} detail={`${bits(outBps)} out, on its own ports`} />
      </div>

      {w.problems.length > 0 && (
        <section className="card ws-section">
          <h2 className="panel-title">Open problems</h2>
          <ul className="ws-problems">
            {w.problems.map(p => (
              <li key={p.id}>
                <Status kind={p.severity}>{p.severity[0].toUpperCase() + p.severity.slice(1)}</Status>
                <Link to={`/devices/${p.device_id}`}>{p.title}</Link>
                <span className="dim">{p.device_name}{p.opened_at ? `, for ${ago(p.opened_at).replace(' ago', '')}` : ''}</span>
              </li>
            ))}
          </ul>
        </section>
      )}

      <section className="card ws-section">
        <h2 className="panel-title">Where its IPs plug in</h2>
        <p className="dim ws-lede">Each IP, its MAC address from the plan or a router's ARP table, and the switch port that MAC address is learned on. {w.hosts.length > 0 && `${count(placed.length)} of ${count(w.hosts.length)} found on a port.`}</p>
        {w.hosts.length === 0 ? (
          <p className="ws-empty">No IPs for {name} yet. Give it a subnet or an IP, and {brandName()} follows them to the switch ports they use.</p>
        ) : <Chain hosts={w.hosts} more={w.more_hosts} />}
      </section>
    </>
  )
}

function Fact({ label, value, detail, bad, onClick }: { label: string; value: string; detail?: string; bad?: boolean; onClick?: () => void }) {
  const body = <><span className="ws-fact-label">{label}</span><span className="ws-fact-value">{value}</span>{detail && <span className="ws-fact-detail">{detail}</span>}</>
  const cls = bad ? 'ws-fact bad' : 'ws-fact'
  return onClick ? <button type="button" className={cls} onClick={onClick}>{body}</button> : <div className={cls}>{body}</div>
}

// One row per IP, read left to right like a cable: address, MAC address, switch port.
function Chain({ hosts, more }: { hosts: WsHost[]; more: boolean }) {
  const [filter, setFilter] = useState<'all' | 'placed' | 'unplaced'>('all')
  const shown = hosts.filter(h => filter === 'all' || (filter === 'placed') === !!h.port)
  return (
    <>
      <div className="subtabs ws-chain-filter" role="group" aria-label="Show">
        {(['all', 'placed', 'unplaced'] as const).map(f => <button key={f} type="button" aria-pressed={filter === f} onClick={() => setFilter(f)}>{f === 'all' ? 'All' : f === 'placed' ? 'On a port' : 'Not found on a port'}</button>)}
      </div>
      <ol className="ws-chain" aria-label="IPs and where they plug in">
        {shown.map(h => (
          <li key={h.address} className={h.port ? 'ws-link' : 'ws-link loose'}>
            <span className="ws-node"><b className="mono">{h.address}</b>{h.name && <small>{h.name}</small>}</span>
            <ArrowRight className="ws-arrow" size={14} aria-hidden="true" />
            <span className="ws-node">{h.mac ? <b className="mono">{h.mac}</b> : <span className="dim">No MAC address known</span>}</span>
            <ArrowRight className="ws-arrow" size={14} aria-hidden="true" />
            <span className="ws-node ws-port">
              {h.port ? (
                <>
                  <b><Link to={`/devices/${h.device_id}`}>{h.device_name}</Link> <span className="mono">{h.port_id ? <Link to={`/devices/${h.device_id}/ports/${h.port_id}`}>{h.port}</Link> : h.port}</span></b>
                  <small>{h.port_up === false ? <Status kind="critical">Port down</Status> : h.port_up ? <Status kind="good">Up</Status> : null}{h.vlan && <span>VLAN {h.vlan}</span>}{h.last_seen && <span>seen {ago(h.last_seen)}</span>}</small>
                </>
              ) : <span className="dim">{h.mac ? 'Not learned on a host port' : 'Not seen on the network'}</span>}
            </span>
          </li>
        ))}
      </ol>
      {more && <p className="dim">Showing the first {count(hosts.length)} IPs.</p>}
    </>
  )
}

function Why({ why }: { why: string[] }) {
  return <span className="slist-flags">{why.map(y => <span key={y} className={y === 'assigned' ? 'flag good' : 'flag off'}>{WHY[y] ?? y}</span>)}</span>
}

function Devices({ w, canWrite, onRemove }: { w: Workspace; canWrite: boolean; onRemove: (id: string) => void }) {
  if (w.devices.length === 0) return <section className="card ws-section"><p className="ws-empty">No devices yet. Add the ones it uses, or give it IPs and VLANs and {brandName()} finds them.</p></section>
  return (
    <ul className="slist static" aria-label="Devices">
      {w.devices.map(d => (
        <li key={d.id} className="slist-row">
          <div><Link className="slist-name" to={`/devices/${d.id}`}>{d.name}</Link><span className="slist-sub mono">{d.host}</span></div>
          <div className="slist-facts">{deviceUp(d) ? <Status kind="good">Up</Status> : <Status kind="critical">{d.status === 'snmp_down' ? 'SNMP not answering' : 'Down'}</Status>}{d.problems > 0 && <span className="ws-count-bad">{count(d.problems)} open {d.problems === 1 ? 'problem' : 'problems'}</span>}</div>
          <Why why={d.why} />
          <div className="slist-side">{canWrite && d.assigned && <button type="button" className="btn small" onClick={() => onRemove(d.id)}>Remove</button>}</div>
        </li>
      ))}
    </ul>
  )
}

function mode(p: WsPort) {
  if (p.trunk) return `Trunk${p.vlans.length ? `, VLANs ${p.vlans.slice(0, 8).join(', ')}${p.vlans.length > 8 ? ` and ${p.vlans.length - 8} more` : ''}` : ''}`
  return p.pvid ? `Access, VLAN ${p.pvid}` : ''
}

function Ports({ w, canWrite, onRemove }: { w: Workspace; canWrite: boolean; onRemove: (id: string) => void }) {
  if (w.ports.length === 0) return <section className="card ws-section"><p className="ws-empty">No ports yet. Add them by hand, put its name in their descriptions, or give it a VLAN.</p></section>
  return (
    <section className="card ws-section">
      <div className="tbl"><table>
        <thead><tr><th>Device</th><th>Port</th><th>Description</th><th>State</th><th>Mode</th><th className="num">In</th><th className="num">Out</th><th>Why it's here</th>{canWrite && <th />}</tr></thead>
        <tbody>{w.ports.map(p => (
          <tr key={p.id}>
            <td className="nw"><Link to={`/devices/${p.device_id}`}>{p.device_name}</Link></td>
            <td className="nw mono"><Link to={`/devices/${p.device_id}/ports/${p.id}`}>{p.name}</Link></td>
            <td>{p.alias || <span className="dim">–</span>}</td>
            <td className="nw">{!p.admin_up ? <Status kind="off">Disabled</Status> : p.oper_up ? <Status kind="good">Up</Status> : <Status kind="critical">Down</Status>}</td>
            <td className="nw">{mode(p) || <span className="dim">–</span>}</td>
            <td className="num nw">{bits(p.in_bps)}</td>
            <td className="num nw">{bits(p.out_bps)}</td>
            <td><Why why={p.why} /></td>
            {canWrite && <td>{p.assigned && <button type="button" className="btn small" onClick={() => onRemove(p.id)}>Remove</button>}</td>}
          </tr>
        ))}</tbody>
      </table></div>
    </section>
  )
}

function VLANs({ w }: { w: Workspace }) {
  if (w.vlans.length === 0) return <section className="card ws-section"><p className="ws-empty">No VLANs yet. Link VLANs to it on the VLANs page, or link a subnet that has one.</p></section>
  return (
    <ul className="slist static" aria-label="VLANs">
      {w.vlans.map(v => (
        <li key={v.id} className="slist-row">
          <div><Link className="slist-name" to={`/ipam/vlans/${v.id}`}>VLAN {v.number}</Link><span className="slist-sub">{v.name || 'No name'}</span></div>
          <div className="slist-facts">{v.devices === 0 ? 'Not seen on any monitored port' : `On ${count(v.devices)} ${v.devices === 1 ? 'device' : 'devices'}`}</div>
          <div className="slist-flags">
            {v.access > 0 && <span className="flag off">{count(v.access)} access {v.access === 1 ? 'port' : 'ports'}</span>}
            {v.trunks > 0 && <span className="flag off">{count(v.trunks)} {v.trunks === 1 ? 'trunk' : 'trunks'}</span>}
          </div>
          <div className="slist-side" />
        </li>
      ))}
    </ul>
  )
}

function AddMembers({ id, name, w, onClose }: { id: string; name: string; w: Workspace; onClose: () => void }) {
  const queryClient = useQueryClient()
  const devices = useQuery({ queryKey: ['devices'], queryFn: () => api.get<Device[]>('/devices') })
  const [device, setDevice] = useState('')
  const [search, setSearch] = useState('')
  const [picked, setPicked] = useState<string[]>([])
  const [wholeDevice, setWholeDevice] = useState(true)
  const ports = useQuery({ queryKey: ['device-ports', device], enabled: !!device, queryFn: () => api.get<Port[]>(`/devices/${device}/ports`) })
  const given = useMemo(() => new Set([...w.devices.filter(d => d.assigned).map(d => d.id), ...w.ports.filter(p => p.assigned).map(p => p.id)]), [w])
  const shownPorts = (ports.data ?? []).filter(p => !search || `${p.name} ${p.alias}`.toLowerCase().includes(search.toLowerCase()))
  const save = useMutation({
    mutationFn: async () => {
      if (wholeDevice) await api.put(`/ipam/clients/${id}/devices/${device}`)
      for (const p of picked) await api.put(`/ipam/clients/${id}/ports/${p}`)
    },
    onSuccess: () => { queryClient.invalidateQueries({ queryKey: ['ipam', 'workspace', id] }); onClose() },
  })
  const nothing = !device || (!wholeDevice && picked.length === 0)
  return (
    <Drawer wide open onClose={onClose} onSubmit={() => save.mutate()} title={`Add to ${name}`}
      sub={`Add a device, its ports, or both. What ${brandName()} finds from its IPs and VLANs is added for you.`}
      footer={<><button className="btn primary" disabled={nothing || save.isPending}>{save.isPending ? 'Adding…' : 'Add'}</button><button type="button" className="btn" onClick={onClose}>Cancel</button></>}>
      {save.isError && <div className="flash" role="alert">{save.error.message}</div>}
      <label className="field">Device
        <select className="input" required value={device} onChange={e => { setDevice(e.target.value); setPicked([]); setSearch('') }}>
          <option value="">Choose a device</option>
          {devices.data?.map(d => <option key={d.id} value={d.id}>{deviceName(d)}{given.has(d.id) ? ' (added)' : ''}</option>)}
        </select>
      </label>
      {device && (
        <>
          <label className="check"><input type="checkbox" checked={wholeDevice} onChange={e => setWholeDevice(e.target.checked)} /> Add the device itself</label>
          <fieldset className="drawer-checks">
            <legend>Ports {picked.length > 0 && <span className="dim">({count(picked.length)} chosen)</span>}</legend>
            <input className="input" type="search" placeholder="Find a port by name or description" value={search} onChange={e => setSearch(e.target.value)} aria-label="Find a port" />
            {ports.isPending && <p role="status" className="loading">Loading…</p>}
            {ports.data?.length === 0 && <p className="dim">This device has no ports.</p>}
            <div className="ws-port-pick">
              {shownPorts.slice(0, 200).map(p => (
                <label key={p.id} className="check">
                  <input type="checkbox" disabled={given.has(p.id)} checked={given.has(p.id) || picked.includes(p.id)} onChange={e => setPicked(e.target.checked ? [...picked, p.id] : picked.filter(x => x !== p.id))} />
                  <span><span className="mono">{p.name}</span>{p.alias && <span className="dim"> {p.alias}</span>}{given.has(p.id) && <span className="dim"> (added)</span>}</span>
                </label>
              ))}
            </div>
            {shownPorts.length > 200 && <p className="dim">Showing 200 of {count(shownPorts.length)}. Search to narrow it down.</p>}
          </fieldset>
        </>
      )}
    </Drawer>
  )
}

// One CSV per tab: the chain, the devices, the ports or the VLANs, as shown.
function exportTab(tab: Tab, w: Workspace, name: string) {
  const why = (list: string[]) => list.map(y => WHY[y] ?? y).join('; ')
  const tables: Record<Exclude<Tab, 'addresses'>, [string, (string | number)[][]]> = {
    overview: ['where-ips-plug-in', [['IP', 'Name', 'MAC address', 'Device', 'Port', 'Port state', 'VLAN', 'Last seen'],
      ...w.hosts.map(h => [h.address, h.name, h.mac, h.device_name, h.port, h.port ? (h.port_up === false ? 'down' : h.port_up ? 'up' : '') : '', h.vlan, h.last_seen ?? ''])]],
    devices: ['devices', [['Device', 'Address', 'Status', 'Open problems', 'Why'], ...w.devices.map(d => [d.name, d.host, d.status, d.problems, why(d.why)])]],
    ports: ['ports', [['Device', 'Port', 'Description', 'State', 'Mode', 'In (bit/s)', 'Out (bit/s)', 'Why'],
      ...w.ports.map(p => [p.device_name, p.name, p.alias, !p.admin_up ? 'disabled' : p.oper_up ? 'up' : 'down', mode(p), Math.round(p.in_bps), Math.round(p.out_bps), why(p.why)])]],
    vlans: ['vlans', [['VLAN', 'Name', 'Access ports', 'Trunks', 'Devices'], ...w.vlans.map(v => [v.number, v.name, v.access, v.trunks, v.devices])]],
  }
  if (tab === 'addresses') return
  const [part, rows] = tables[tab]
  const text = rows.map(csvRow).join('\n') + '\n'
  const url = URL.createObjectURL(new Blob([text], { type: 'text/csv' }))
  const a = document.createElement('a')
  a.href = url
  a.download = `${name.replace(/[^\w.-]+/g, '-')}-${part}.csv`
  a.click()
  URL.revokeObjectURL(url)
}

interface Rules { group_ids: string[]; port_patterns: string[] }

function RulesDrawer({ id, name, onClose }: { id: string; name: string; onClose: () => void }) {
  const queryClient = useQueryClient()
  const rules = useQuery({ queryKey: ['ipam', 'workspace-rules', id], queryFn: () => api.get<Rules>(`/ipam/clients/${id}/rules`) })
  const groups = useQuery({ queryKey: ['groups'], queryFn: () => api.get<DeviceGroup[]>('/groups') })
  const [picked, setPicked] = useState<string[] | null>(null)
  const [patterns, setPatterns] = useState<string | null>(null)
  const chosen = picked ?? rules.data?.group_ids ?? []
  const text = patterns ?? rules.data?.port_patterns.join('\n') ?? ''
  const save = useMutation({
    mutationFn: () => api.put(`/ipam/clients/${id}/rules`, { group_ids: chosen, port_patterns: text.split('\n') }),
    onSuccess: () => { queryClient.invalidateQueries({ queryKey: ['ipam'] }); queryClient.invalidateQueries({ queryKey: ['affected'] }); onClose() },
  })
  return (
    <Drawer wide open onClose={onClose} onSubmit={() => save.mutate()} title={`Rules for ${name}`}
      sub="Devices and ports that match join on their own, now and when they're added later."
      footer={<><button className="btn primary" disabled={!rules.data || save.isPending}>{save.isPending ? 'Saving…' : 'Save rules'}</button><button type="button" className="btn" onClick={onClose}>Cancel</button></>}>
      {save.isError && <div className="flash" role="alert">{save.error.message}</div>}
      {rules.isError && <div className="notice" role="alert">{rules.error.message}</div>}
      <fieldset className="drawer-checks">
        <legend>Device groups</legend>
        {groups.data?.length === 0 && <p className="dim">No device groups yet. <Link to="/settings/groups">Make one</Link> with rules such as location or name, then choose it here.</p>}
        {groups.data?.map(g => (
          <label key={g.id} className="check"><input type="checkbox" checked={chosen.includes(g.id)} onChange={e => setPicked(e.target.checked ? [...chosen, g.id] : chosen.filter(x => x !== g.id))} /> {g.name}</label>
        ))}
        <span className="hint">Every device in a ticked group is part of {name}.</span>
      </fieldset>
      <label className="field">Port descriptions
        <textarea className="input mono" rows={5} spellCheck={false} value={text} onChange={e => setPatterns(e.target.value)} placeholder={'ACME-*\ncust:acme'} />
        <span className="hint">One per line. Plain text is found anywhere in a port's description. With * or ? the whole description must match. Ports that already name {name} are included without a rule.</span>
      </label>
    </Drawer>
  )
}
