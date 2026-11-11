import { useQuery } from '@tanstack/react-query'
import { Cable, Search } from 'lucide-react'
import { useState } from 'react'
import { Link, useSearchParams } from 'react-router-dom'
import { Status, usePageTitle } from '../components/ui'
import { api } from '../lib/api'
import { ago, count, speed } from '../lib/format'
import { brandName } from '../lib/brand'

interface Sighting {
  device_id: string
  device_name: string
  port: string
  port_id: string
  port_alias: string
  port_up: boolean | null
  speed_bps: number
  vlan: string
  macs_on_port: number
  neighbour: string
  last_seen: string
  edge: boolean
}
interface ArpSighting { device_id: string; device_name: string; address: string; interface: string; type: string; last_seen: string }
interface Location { mac: string; addresses: string[]; names: string[]; sightings: Sighting[]; arp: ArpSighting[]; best: Sighting | null }
interface LocateResult { query: string; kind: 'mac' | 'ip' | 'name'; locations: Location[] }

function PortLink({ s }: { s: Sighting }) {
  const label = <><strong>{s.port}</strong>{s.port_alias && <span className="dim"> {s.port_alias}</span>}</>
  return s.port_id ? <Link to={`/devices/${s.device_id}/ports/${s.port_id}`}>{label}</Link> : label
}

function Found({ loc }: { loc: Location }) {
  const best = loc.best
  return (
    <section className="panel locate-result">
      <div className="locate-id">
        <span className="mono">{loc.mac}</span>
        {loc.addresses.map(a => <span key={a} className="mono">{a}</span>)}
        {loc.names.map(n => <span key={n}>{n}</span>)}
      </div>
      {best ? (
        <div className="locate-best">
          <Cable size={28} aria-hidden="true" />
          <div>
            <p className="locate-where">Plugged into <PortLink s={best} /> on <Link to={`/devices/${best.device_id}`}>{best.device_name}</Link></p>
            <p className="dim">
              {best.vlan && `VLAN ${best.vlan} · `}
              {best.port_up == null ? '' : best.port_up ? `Port up${best.speed_bps ? ` at ${speed(best.speed_bps)}` : ''} · ` : 'Port down · '}
              {best.macs_on_port === 1 ? 'the only address on this port' : `${count(best.macs_on_port)} addresses on this port`} · seen {ago(best.last_seen)}
            </p>
            {!best.edge && <p className="locate-note">This port carries many addresses, so there may be an unmonitored switch or access point between it and the host.</p>}
          </div>
        </div>
      ) : (
        <p className="locate-note">{loc.sightings.length
          ? 'Only seen on links between switches. The switch it is plugged into is not monitored, or its MAC address table is not read yet.'
          : `Not in any MAC address table. The host may be off, behind a router, or on a switch ${brandName()} does not read. Tables are read every 15 minutes.`}</p>
      )}
      {loc.sightings.length > 0 && (<>
        <h3 className="locate-sub">Every switch that sees it</h3>
        <div className="tbl"><table className="table">
          
          <thead><tr><th>Switch</th><th>Port</th><th>VLAN</th><th>Addresses on port</th><th>Leads to</th><th>Seen</th></tr></thead>
          <tbody>
            {loc.sightings.map(s => (
              <tr key={s.device_id + s.port + s.vlan}>
                <td><Link to={`/devices/${s.device_id}`}>{s.device_name}</Link></td>
                <td><PortLink s={s} /></td>
                <td>{s.vlan || '–'}</td>
                <td>{count(s.macs_on_port)}</td>
                <td>{s.neighbour ? <span>Switch {s.neighbour}</span> : s.edge ? <Status kind="good">The host</Status> : <span className="dim">Several hosts</span>}</td>
                <td>{ago(s.last_seen)}</td>
              </tr>
            ))}
          </tbody>
        </table></div>
      </>)}
      {loc.arp.length > 0 && (<>
        <h3 className="locate-sub">Routers and servers that know its IP address</h3>
        <div className="tbl"><table className="table">
          
          <thead><tr><th>Device</th><th>IP address</th><th>Interface</th><th>Entry</th><th>Seen</th></tr></thead>
          <tbody>
            {loc.arp.map(a => (
              <tr key={a.device_id + a.address + a.interface}>
                <td><Link to={`/devices/${a.device_id}`}>{a.device_name}</Link></td>
                <td className="mono">{a.address}</td>
                <td>{a.interface || '–'}</td>
                <td>{a.type || '–'}</td>
                <td>{ago(a.last_seen)}</td>
              </tr>
            ))}
          </tbody>
        </table></div>
      </>)}
    </section>
  )
}

function LocateForm({ q, onFind }: { q: string; onFind: (q: string) => void }) {
  const [text, setText] = useState(q)
  return (
    <form className="panel locate-form" role="search" onSubmit={e => { e.preventDefault(); onFind(text.trim()) }}>
      <label className="sr-only" htmlFor="locate-q">IP address, MAC address or name</label>
      <input id="locate-q" className="input" autoFocus value={text} onChange={e => setText(e.target.value)} placeholder="10.0.10.25, 00:11:22:33:44:55 or printer-2" />
      <button type="submit" className="btn primary"><Search size={15} aria-hidden="true" /> Find</button>
    </form>
  )
}

// Where a host is plugged in, from its IP address, MAC address or name.
export function Locate() {
  usePageTitle('Find a host')
  const [params, setParams] = useSearchParams()
  const q = params.get('q') ?? ''
  const found = useQuery({ queryKey: ['locate', q], queryFn: () => api.get<LocateResult>(`/locate?q=${encodeURIComponent(q)}`), enabled: q !== '' })
  const r = found.data
  return (
    <>
      <div className="head">
        <h1>Find a host<span className="sub">Type an IP address, MAC address or name to find the switch port it is plugged into.</span></h1>
      </div>
      <LocateForm key={q} q={q} onFind={next => setParams(next ? { q: next } : {})} />
      {found.isPending && q && <p role="status" className="loading">Looking…</p>}
      {found.isError && <div className="notice" role="alert">{found.error.message}</div>}
      {r && r.locations.length === 0 && (
        <p className="panel locate-note">{r.kind === 'ip'
          ? `No router's ARP table has ${r.query}, so its MAC address is not known. Make sure the router for that subnet is monitored over SNMP.`
          : r.kind === 'mac' ? `${r.query} is not in any table ${brandName()} reads.` : `Nothing in the address plan is called ${r.query}. Try its IP or MAC address.`}</p>
      )}
      {r?.locations.map(loc => <Found key={loc.mac} loc={loc} />)}
    </>
  )
}
