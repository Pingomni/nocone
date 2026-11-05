import { Status, Tile } from '../components/ui'
import { ago, count } from '../lib/format'
import type { DeviceEvent, Entity } from '../lib/types'
import { EventLog } from './ActivityLog'

const SERVICE_RANK: Record<string, number> = { critical: 0, warning: 1, ok: 2 }

function sinceText(unix: string | undefined) {
  if (!unix) return '–'
  const at = new Date(Number(unix) * 1000)
  return at.toLocaleString(undefined, { day: 'numeric', month: 'short', hour: '2-digit', minute: '2-digit' })
}

// A server's services, read from systemd over SNMP or from the agent: trouble first.
export function ServiceTable({ services }: { services: Entity[] }) {
  const sorted = [...services].sort((a, b) => (SERVICE_RANK[a.state] ?? 3) - (SERVICE_RANK[b.state] ?? 3) || a.name.localeCompare(b.name))
  return (
    <div className="tbl"><table>
      <thead><tr><th>Service</th><th>State</th><th>Since</th><th className="num" title="Times systemd restarted it by itself after it stopped or crashed">Auto-restarts</th><th>Last restart</th><th className="num">PID</th></tr></thead>
      <tbody>{sorted.map(s => {
        const a = s.attrs ?? {}
        return (
          <tr key={s.id}>
            <td><strong>{s.name}</strong>{a.watched === '1' && <small className="dim" title="Listed in /etc/nocone/watched-services, so it's always reported"> watched</small>}</td>
            <td><Status kind={s.state === 'ok' ? 'good' : s.state === 'warning' ? 'warning' : 'critical'}>{s.state_text || s.state}</Status></td>
            <td className="nw" title={a.since ? new Date(Number(a.since) * 1000).toLocaleString() : undefined}>{s.state === 'ok' ? sinceText(a.since) : '–'}</td>
            <td className="num">{a.restarts ?? '–'}</td>
            <td className="nw">{a.restarted_at ? new Date(a.restarted_at).toLocaleString(undefined, { day: 'numeric', month: 'short', hour: '2-digit', minute: '2-digit' }) : '–'}</td>
            <td className="num mono">{a.pid ?? '–'}</td>
          </tr>
        )
      })}</tbody>
    </table></div>
  )
}


// The applications a server runs, with what's happened to them: the device's own services and its
// restarts, stops and starts, apart from its hardware and the operating system.
export function AppsTab({ services, events }: { services: Entity[]; events: DeviceEvent[] }) {
  const down = services.filter(s => s.state !== 'ok')
  const day = Date.now() - 86_400_000
  const restartedToday = services.filter(s => s.attrs?.restarted_at && new Date(s.attrs.restarted_at).getTime() > day)
  const names = services.map(s => s.name)
  // What happened to these services: restarts, and each one going down or coming back.
  const history = events.filter(e => /^Service .+ restarted$/.test(e.message) || names.some(n => e.message.startsWith(`${n} is now `)))
  const lastRestart = services.map(s => s.attrs?.restarted_at).filter(Boolean).sort().pop()
  return (
    <>
      <div className="apps-tiles">
        <Tile className="" label="Apps running" value={`${count(services.length - down.length)} of ${count(services.length)}`} detail={down.length ? `${count(down.length)} not running` : 'All running'} />
        <Tile className="" label="Restarted in 24 hours" value={count(restartedToday.length)} detail={restartedToday.length ? restartedToday.map(s => s.name).join(', ') : 'None'} />
        <Tile className="" label="Last restart" value={lastRestart ? ago(lastRestart) : '–'} detail={lastRestart ? new Date(lastRestart).toLocaleString() : 'None seen yet'} />
      </div>
      <section className="card">
        <h2 className="panel-title">Apps</h2>
        <ServiceTable services={services} />
        <p className="dim apps-note">Well-known applications, services installed in /etc/systemd/system, and any listed in /etc/snmp/nocone-watched-services on the server. The operating system's own services aren't shown. <strong>Service down</strong> and <strong>Service restarted</strong> alerts cover them.</p>
      </section>
      <section className="card apps-history">
        <h2 className="panel-title">What happened <small className="dim">restarts, stops and starts</small></h2>
        <EventLog events={history} limit={30} />
      </section>
    </>
  )
}
