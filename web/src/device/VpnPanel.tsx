import { useState } from 'react'
import { Link } from 'react-router-dom'
import { Status } from '../components/ui'
import { ago, bits, duration } from '../lib/format'
import type { Entity } from '../lib/types'
import { readingHistoryPath } from './readingHistory'

/** The far ends of a device's site-to-site VPN tunnels: down first, then by address. */
export function vpnPeers(entities: Entity[]): Entity[] {
  const rank = (e: Entity) => (e.state === 'critical' ? 0 : e.state === 'warning' ? 1 : 2)
  return entities.filter(e => e.kind === 'vpn_tunnel' && e.attrs?.role === 'peer' && !e.ignored)
    .sort((a, b) => rank(a) - rank(b) || (a.attrs.remote ?? '').localeCompare(b.attrs.remote ?? '', undefined, { numeric: true }))
}

/** The pairs of networks each far end's tunnels carry, by the far end's address. */
export function vpnNetworks(entities: Entity[]): Map<string, { local: string; remote: string }[]> {
  const out = new Map<string, { local: string; remote: string }[]>()
  for (const e of entities) {
    if (e.kind !== 'vpn_network' || !e.attrs?.peer) continue
    out.set(e.attrs.peer, [...(out.get(e.attrs.peer) ?? []), { local: e.attrs.local ?? '', remote: e.attrs.remote ?? '' }])
  }
  for (const list of out.values()) list.sort((a, b) => a.remote.localeCompare(b.remote, undefined, { numeric: true }) || a.local.localeCompare(b.local, undefined, { numeric: true }))
  return out
}

const SHOWN = 3

function Networks({ pairs }: { pairs?: { local: string; remote: string }[] }) {
  const [all, setAll] = useState(false)
  if (!pairs?.length) return <span className="dim">–</span>
  // What's at the far end is what tells sites apart, so it leads. One local network is said once.
  const locals = [...new Set(pairs.map(p => p.local))]
  const shown = all ? pairs : pairs.slice(0, SHOWN)
  return (
    <div className="vpn-nets">
      <ul>{shown.map(p => <li key={p.local + p.remote}><b>{p.remote}</b>{locals.length > 1 && <span className="dim"> from {p.local}</span>}</li>)}</ul>
      {locals.length === 1 && <span className="dim vpn-local">from {locals[0]}</span>}
      {pairs.length > SHOWN && <button type="button" className="ipam-link" aria-expanded={all} onClick={() => setAll(!all)}>{all ? 'Show fewer' : `${pairs.length - SHOWN} more`}</button>}
    </div>
  )
}

// A firewall with many tunnels is asked two things: which sites are cut off, and which tunnel carries
// a given network. So the ones that are down lead, and the search looks in the networks too.
export function VpnTab({ deviceId, entities }: { deviceId: string; entities: Entity[] }) {
  const peers = vpnPeers(entities)
  const networks = vpnNetworks(entities)
  const [find, setFind] = useState('')
  const [only, setOnly] = useState<'all' | 'down'>('all')
  const down = peers.filter(e => e.state === 'critical')
  const q = find.trim().toLowerCase()
  const shown = peers.filter(e => (only === 'all' || e.state === 'critical') && (!q || [e.attrs.remote, e.attrs.identity, ...(networks.get(e.attrs.remote) ?? []).flatMap(p => [p.local, p.remote])].some(text => text?.toLowerCase().includes(q))))
  return (
    <section className="panel vpn-panel">
      <div className="vpn-bar">
        <h2 className="panel-title">Site-to-site VPN</h2>
        <div className="segmented" role="group" aria-label="Which tunnels">
          <button type="button" aria-pressed={only === 'all'} onClick={() => setOnly('all')}>All <span>{peers.length}</span></button>
          <button type="button" aria-pressed={only === 'down'} onClick={() => setOnly('down')}>Down <span>{down.length}</span></button>
        </div>
        <input className="input compact" type="search" placeholder="Find an address or network" aria-label="Find an address or network" value={find} onChange={e => setFind(e.target.value)} />
      </div>
      {shown.length === 0 ? <p className="dim">{only === 'down' && !q ? 'No tunnel is down.' : 'Nothing matches.'}</p> : (
        <div className="tbl"><table>
          <thead><tr><th>Far end</th><th>Status</th><th>Networks at the far end</th><th className="num">Tunnels</th><th>Since</th><th className="num">Traffic now</th></tr></thead>
          <tbody>
            {shown.map(e => {
              const upFor = Number(e.attrs.up_for_s)
              return (
                <tr key={e.id}>
                  <td><Link className="mono" to={readingHistoryPath(deviceId, e)} title="Open its traffic history">{e.attrs.remote}</Link>{e.attrs.identity && <div className="dim vpn-name">{e.attrs.identity}</div>}</td>
                  <td><Status kind={e.state === 'critical' ? 'critical' : e.state === 'warning' ? 'warning' : 'good'}>{e.state_text}</Status></td>
                  <td><Networks pairs={networks.get(e.attrs.remote)} /></td>
                  <td className="num">{e.attrs.tunnels ?? '–'}</td>
                  <td className="nw">{e.state === 'critical' ? (e.attrs.down_since ? `Down ${ago(e.attrs.down_since)}` : '–') : upFor > 0 ? `Up ${duration(upFor)}` : '–'}</td>
                  <td className="num">{e.value == null ? '–' : bits(e.value)}</td>
                </tr>
              )
            })}
          </tbody>
        </table></div>
      )}
      <p className="dim vpn-note">Networks are read every 30 minutes, and kept for a tunnel that's down so you can see what's cut off. A tunnel that stays down for 14 days is taken off this list. A firewall that closes idle tunnels shows them as down until traffic opens them again.</p>
    </section>
  )
}
