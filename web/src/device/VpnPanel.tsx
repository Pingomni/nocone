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

// A firewall with many tunnels is asked one thing first: which sites are cut off. So the ones that
// are down lead, and each row says how long it has been that way.
export function VpnPanel({ deviceId, entities, onOpenAll }: { deviceId: string; entities: Entity[]; onOpenAll: () => void }) {
  const peers = vpnPeers(entities)
  if (!peers.length) return null
  const down = peers.filter(e => e.state === 'critical')
  return (
    <section className="panel vpn-panel">
      <h2 className="panel-title">Site-to-site VPN<span className="vpn-count">{peers.length - down.length} of {peers.length} up</span><button type="button" className="btn small" onClick={onOpenAll}>All readings</button></h2>
      {down.length > 0 && <div className="notice vpn-alert" role="alert">{down.length === 1 ? `The tunnel to ${down[0].attrs.identity || down[0].attrs.remote} is down.` : `${down.length} tunnels are down.`}</div>}
      <div className="tbl"><table>
        <thead><tr><th>Far end</th><th>Status</th><th className="num">Tunnels</th><th>Since</th><th className="num">Traffic now</th></tr></thead>
        <tbody>
          {peers.map(e => {
            const upFor = Number(e.attrs.up_for_s)
            return (
              <tr key={e.id}>
                <td><Link className="mono" to={readingHistoryPath(deviceId, e)} title="Open its traffic history">{e.attrs.remote}</Link>{e.attrs.identity && <span className="dim vpn-name">{e.attrs.identity}</span>}</td>
                <td><Status kind={e.state === 'critical' ? 'critical' : e.state === 'warning' ? 'warning' : 'good'}>{e.state_text}</Status></td>
                <td className="num">{e.attrs.tunnels ?? '–'}</td>
                <td className="nw">{e.state === 'critical' ? (e.attrs.down_since ? `Down ${ago(e.attrs.down_since)}` : '–') : upFor > 0 ? `Up ${duration(upFor)}` : '–'}</td>
                <td className="num">{e.value == null ? '–' : bits(e.value)}</td>
              </tr>
            )
          })}
        </tbody>
      </table></div>
      <p className="dim vpn-note">A tunnel that stays down for 14 days is taken off this list. A firewall that closes idle tunnels shows them as down until traffic opens them again: ignore that reading under All readings if it's expected.</p>
    </section>
  )
}
