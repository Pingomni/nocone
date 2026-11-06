import { useQuery } from '@tanstack/react-query'
import { Link } from 'react-router-dom'
import { Status, Tile, usePageTitle } from '../components/ui'
import { PeriodRow } from '../device/PeriodGraphs'
import { api } from '../lib/api'
import { agoShort, bits, count } from '../lib/format'

interface SubscriberPort { port_id: string; name: string; in_bps: number; out_bps: number; since: string | null }
interface Concentrator {
  device_id: string
  device_name: string
  status: string
  sessions_id: string
  sessions: number | null
  usual: number | null
  state: string
  state_text: string
  leases_id: string
  leases: number | null
  started_last_hour: number
  ended_last_hour: number
  in_bps: number
  out_bps: number
  busiest: SubscriberPort[]
}

const subscriberName = (port: string) => port.replace(/^<(pppoe|l2tp|pptp|sstp|ovpn)-(.*)>$/, '$2')

function ConcentratorPanel({ c }: { c: Concentrator }) {
  const changed = c.state === 'critical' || c.state === 'warning'
  return (
    <section className="panel subs-panel">
      <div className="subs-head">
        <h2><Link to={`/devices/${c.device_id}`}>{c.device_name}</Link></h2>
        {c.status !== 'up' && <Status kind="critical">{c.status === 'down' ? 'Not reachable' : 'Not answering SNMP'}</Status>}
        {changed && <Status kind={c.state === 'critical' ? 'critical' : 'warning'}>Sessions {c.state_text.toLowerCase()}</Status>}
      </div>
      <div className="apps-tiles">
        {c.sessions != null && <Tile className="" label="Sessions now" value={count(c.sessions)} detail={c.usual != null ? `Usually about ${count(Math.round(c.usual))}` : 'Learning what is usual'} />}
        {c.sessions != null && <Tile className="" label="In the last hour" value={`${count(c.started_last_hour)} / ${count(c.ended_last_hour)}`} detail="Connected / disconnected" />}
        {c.sessions != null && <Tile className="" label="Subscriber traffic" value={bits(c.out_bps)} detail={`To subscribers, ${bits(c.in_bps)} from them`} />}
        {c.leases != null && <Tile className="" label="DHCP leases" value={count(c.leases)} detail="Handed out now" />}
      </div>
      {c.sessions_id && <PeriodRow title={`${c.device_name}: sessions`} path={`/devices/${c.device_id}/metrics?kind=entities&ids=${c.sessions_id}`} fmt={v => count(Math.round(v))} unit="value" suffix="sessions" fit />}
      {c.leases_id && <PeriodRow title={`${c.device_name}: DHCP leases`} path={`/devices/${c.device_id}/metrics?kind=entities&ids=${c.leases_id}`} fmt={v => count(Math.round(v))} unit="value" suffix="leases" fit />}
      {c.busiest.length > 0 && (
        <>
          <h3 className="locate-sub">Busiest subscribers now</h3>
          <div className="tbl">
            <table className="table subs-table">
              <thead><tr><th>Subscriber</th><th>Download</th><th>Upload</th><th>Connected</th></tr></thead>
              <tbody>
                {c.busiest.map(p => (
                  <tr key={p.port_id}>
                    <td><Link to={`/devices/${c.device_id}/ports/${p.port_id}`}>{subscriberName(p.name)}</Link></td>
                    <td>{bits(p.out_bps)}</td>
                    <td>{bits(p.in_bps)}</td>
                    <td>{p.since ? agoShort(p.since) : '–'}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        </>
      )}
    </section>
  )
}

// Subscribers on each PPPoE concentrator and DHCP server: how many now and usually, who is busiest,
// and what's coming and going.
export function Subscribers() {
  usePageTitle('Subscribers')
  const list = useQuery({ queryKey: ['subscribers'], queryFn: () => api.get<Concentrator[]>('/subscribers'), refetchInterval: 60_000 })
  const all = list.data ?? []
  const total = all.reduce((n, c) => n + (c.sessions ?? 0), 0)
  return (
    <>
      <div className="head">
        <h1>Subscribers<span className="sub">{all.length ? `${count(total)} sessions on ${count(all.length)} ${all.length === 1 ? 'device' : 'devices'}. A sudden fall opens a problem and an alert.` : 'Sessions on PPPoE concentrators and leases on DHCP servers.'}</span></h1>
      </div>
      {list.isError && <div className="notice" role="alert">{list.error.message}</div>}
      {list.isPending && <p role="status" className="loading">Loading…</p>}
      {list.data && all.length === 0 && <p className="panel locate-note">No device has subscriber sessions or DHCP leases yet. PPPoE, L2TP and similar sessions are counted from a concentrator's session interfaces, and MikroTik reports its DHCP leases.</p>}
      {all.map(c => <ConcentratorPanel key={c.device_id} c={c} />)}
    </>
  )
}
