import { useContext, type CSSProperties } from 'react'
import { Link } from 'react-router-dom'
import { historyPath } from '../charts/history'
import type { Range } from '../charts/RangeSelect'
import { AttentionList, groupAlerts } from '../components/Attention'
import { CountUp, LiveDevices, Ring, TrafficSpark, type PortRole, type RingPart } from '../components/Live'
import { DeviceStatus, Events, Status, Tile } from '../components/ui'
import { bits, count } from '../lib/format'
import { deviceName, type Alert, type Overview, type Problem, type RangeResult, type RoleTraffic } from '../lib/types'
import { alertSilenced } from '../pages/Alerts'
import { AckContext, useLive } from './live'

const useOverview = () => useLive<Overview>(['overview'], '/overview')
const useAlerts = () => useLive<Alert[]>(['alerts'], '/alerts')
const useProblems = () => useLive<Problem[]>(['problems', 'overview'], '/problems')
const useTraffic = (range: Range) => useLive<RangeResult>(['overview-traffic', range], `/overview/traffic?range=${range}`)

const whole = (n: number) => count(Math.round(n))
const percent = (n: number) => `${n.toFixed(1)}%`

const deviceParts = (o: Overview): RingPart[] => [
  { value: o.devices_up, color: 'var(--good)', label: 'up' },
  { value: o.devices_total - o.devices_up - o.devices_unreachable, color: 'var(--warning)', label: 'not answering or waiting' },
  { value: o.devices_unreachable, color: 'var(--critical)', label: 'down' },
]

const portParts = (o: Overview): RingPart[] => [
  { value: o.ports_up, color: 'var(--good)', label: 'up' },
  { value: o.ports_down, color: 'var(--serious)', label: 'down' },
  { value: o.ports_total - o.ports_up - o.ports_down, color: 'var(--neutral)', label: 'disabled' },
]

// The answer to "is my network OK?", before any numbers.
function healthOf(o: Overview, problems: Problem[], fresh: Alert[]) {
  const urgent = o.devices_unreachable + problems.filter(p => p.severity === 'critical').length + fresh.filter(a => a.severity === 'critical').length
  const parts = [
    o.devices_down > 0 ? `${count(o.devices_down)} ${o.devices_down === 1 ? 'device' : 'devices'} not answering` : '',
    problems.length > 0 ? `${count(problems.length)} ${problems.length === 1 ? 'problem' : 'problems'}` : '',
    o.customer_links_down > 0 ? `${count(o.customer_links_down)} customer ${o.customer_links_down === 1 ? 'link' : 'links'} down` : '',
    fresh.length > 0 ? `${count(fresh.length)} new ${fresh.length === 1 ? 'alert' : 'alerts'}` : '',
  ].filter(Boolean)
  if (parts.length === 0) return { kind: 'good' as const, word: 'All clear', title: 'Everything is working', detail: `${count(o.devices_up)} ${o.devices_up === 1 ? 'device' : 'devices'} up, and nothing needs attention.` }
  return { kind: urgent > 0 ? 'critical' as const : 'serious' as const, word: urgent > 0 ? 'Needs attention now' : 'Needs attention', title: parts.join(', '), detail: '' }
}

export function HealthBanner() {
  const o = useOverview().data
  const alerts = useAlerts().data ?? []
  const problems = useProblems().data ?? []
  if (!o) return null
  const banner = healthOf(o, problems.filter(p => !p.acked_at), alerts.filter(a => !a.acked_at && !alertSilenced(a)))
  return (
    <div className={`health-banner ${banner.kind}`} role="status">
      <Status kind={banner.kind}>{banner.word}</Status>
      <span><strong>{banner.title}</strong>{banner.detail && <small>{banner.detail}</small>}</span>
    </div>
  )
}

export function DevicesTile() {
  const o = useOverview().data
  if (!o) return null
  return <Tile className="" label="Devices up" value={<CountUp value={o.devices_up} format={whole} />} visual={<Ring parts={deviceParts(o)} />} detail={`of ${count(o.devices_total)} · ${count(o.devices_down)} down`} />
}

export function PortsTile() {
  const o = useOverview().data
  if (!o) return null
  return <Tile className="" label="Ports up" value={o.ports_total ? <CountUp value={(o.ports_up / o.ports_total) * 100} format={percent} /> : '–'} visual={<Ring parts={portParts(o)} />} detail={`${count(o.ports_up)} of ${count(o.ports_total)} · ${count(o.ports_down)} down, on devices that are up`} />
}

export function AlertsTile() {
  const firing = useAlerts().data ?? []
  const critical = firing.filter(a => a.severity === 'critical').length
  const serious = firing.filter(a => a.severity === 'serious').length
  const worst = critical ? 'var(--critical)' : serious ? 'var(--serious)' : 'var(--warning)'
  return <Tile className="" label="Active alerts" value={<CountUp value={firing.length} format={whole} />} visual={<Ring pulse={firing.length ? worst : undefined} parts={firing.length ? [{ value: critical, color: 'var(--critical)', label: 'critical' }, { value: serious, color: 'var(--serious)', label: 'serious' }, { value: firing.length - critical - serious, color: 'var(--warning)', label: 'warning' }] : [{ value: 1, color: 'var(--good)', label: 'all clear' }]} />} detail={firing.length ? `${count(critical)} critical · ${count(serious)} serious · ${count(firing.length - critical - serious)} warning` : 'Nothing needs attention'} />
}

export function TrafficTile({ range }: { range: Range }) {
  const o = useOverview().data
  const traffic = useTraffic(range)
  if (!o) return null
  return <Tile className="" label="Traffic now" value={<CountUp value={o.in_bps} format={bits} />} unit="in" visual={<Link to={historyPath('Traffic, all ports', { src: '/overview/traffic', mirror: true })} title="Open with its whole history" aria-label="Traffic history"><TrafficSpark data={traffic.data} /></Link>} detail={`${bits(o.out_bps)} out · all ports`} />
}

// Devices and ports, side by side in one card.
export function NetworkSummary() {
  const o = useOverview().data
  if (!o) return null
  return (
    <div className="combo combo-2">
      <Link className="combo-cell" to="/devices">
        <span className="combo-text">
          <span className="label">Devices up</span>
          <span className="combo-value"><CountUp value={o.devices_up} format={whole} /></span>
          <span className="combo-detail">of {count(o.devices_total)} · {count(o.devices_down)} down</span>
        </span>
        <span className="combo-ring"><Ring parts={deviceParts(o)} /></span>
      </Link>
      <Link className="combo-cell" to="/ports" title="Ports down are counted on devices that are up">
        <span className="combo-text">
          <span className="label">Ports up</span>
          <span className="combo-value">{o.ports_total ? <CountUp value={(o.ports_up / o.ports_total) * 100} format={percent} /> : '–'}</span>
          <span className="combo-detail">{count(o.ports_up)} of {count(o.ports_total)} · {count(o.ports_down)} down</span>
        </span>
        <span className="combo-ring"><Ring parts={portParts(o)} /></span>
      </Link>
    </div>
  )
}

const ROLE_CELLS: Record<PortRole, { label: string; prefix: string }> = {
  uplink: { label: 'Uplink', prefix: 'UPLINK:' },
  exchange: { label: 'Exchange', prefix: 'EX:' },
}

function RoleCell({ role, total, range }: { role: PortRole; total: RoleTraffic; range: Range }) {
  const { label, prefix } = ROLE_CELLS[role]
  const history = useLive<RangeResult>(['role-traffic', role, range], `/overview/role-traffic?role=${role}&range=${range}`, total.ports > 0)
  if (total.ports === 0) {
    return (
      <Link className="combo-cell" to={`/connections?role=${role}`}>
        <span className="combo-text">
          <span className="label">{label}</span>
          <span className="combo-detail combo-hint">No ports yet. Start a description with <code>{prefix}</code></span>
        </span>
      </Link>
    )
  }
  return (
    <div className="combo-cell">
      <Link className="combo-text" to={`/connections?role=${role}`}>
        <span className="label">{label} <small>{count(total.ports)} {total.ports === 1 ? 'port' : 'ports'}{total.down > 0 && <span className="role-down">, {count(total.down)} down</span>}</small></span>
        <span className="combo-rates"><CountUp value={total.in_bps} format={bits} /><small> in</small></span>
        <span className="combo-rates"><CountUp value={total.out_bps} format={bits} /><small> out</small></span>
      </Link>
      <Link className="combo-spark" to={historyPath(`${label} traffic`, { src: `/overview/role-traffic?role=${role}`, mirror: true })} title="Open with its whole history" aria-label={`${label} traffic history`}><TrafficSpark data={history.data} /></Link>
    </div>
  )
}

// All traffic, uplinks and exchanges, side by side in one card.
export function TrafficSummary({ range }: { range: Range }) {
  const o = useOverview().data
  const traffic = useTraffic(range)
  if (!o) return null
  return (
    <div className="combo combo-3">
      <div className="combo-cell" title="Traffic that crosses two devices counts twice">
        <Link className="combo-text" to="/ports">
          <span className="label">Traffic now <small>all ports</small></span>
          <span className="combo-rates"><CountUp value={o.in_bps} format={bits} /><small> in</small></span>
          <span className="combo-rates"><CountUp value={o.out_bps} format={bits} /><small> out</small></span>
        </Link>
        <Link className="combo-spark" to={historyPath('Traffic, all ports', { src: '/overview/traffic', mirror: true })} title="Open with its whole history" aria-label="Traffic history"><TrafficSpark data={traffic.data} /></Link>
      </div>
      <RoleCell role="uplink" total={o.uplink} range={range} />
      <RoleCell role="exchange" total={o.exchange} range={range} />
    </div>
  )
}

/** Whether there's anything for the attention module to show. */
export const attentionCount = (problems: Problem[], alerts: Alert[]) => problems.length + groupAlerts(alerts).length

export function AttentionModule() {
  const canAck = useContext(AckContext)
  const alerts = useAlerts().data ?? []
  const problems = useProblems().data ?? []
  const total = attentionCount(problems, alerts)
  if (total === 0) return <p className="dim widget-empty">Nothing needs attention.</p>
  return (
    <>
      <AttentionList problems={problems} alerts={alerts} canAck={canAck} limit={6} />
      {total > 6 && <p className="widget-more"><Link className="btn small" to="/alerts">View all {count(total)}</Link></p>}
    </>
  )
}

export function RecentChanges() {
  const o = useOverview().data
  if (!o) return null
  return <Events events={o.events} showDevice />
}

export function LiveNetwork() {
  const o = useOverview().data
  if (!o) return null
  return (
    <>
      <p className="flow-key widget-key"><i className="in" />Inbound <i className="out" />Outbound · dots speed up with traffic{o.devices_total > o.devices.length ? ` · ${count(o.devices.length)} of ${count(o.devices_total)}` : ''} · <Link to="/devices">All devices</Link></p>
      <LiveDevices devices={o.devices} />
    </>
  )
}

export function BusiestPorts() {
  const o = useOverview().data
  if (!o) return null
  if (o.busiest_ports.length === 0) return <p className="dim widget-empty">No port data yet.</p>
  return (
    <div className="bars live">
      {o.busiest_ports.map(p => {
        const use = (Math.max(p.in_bps, p.out_bps) / p.speed_bps) * 100
        return (
          <div className="bar-row" key={p.id}>
            <Link to={`/devices/${p.device_id}/ports/${p.id}`} title={`${p.device_name} ${p.name}`}>{p.device_name} {p.name}</Link>
            <div className="bar-track"><div className="bar-fill" style={{ width: `${Math.min(100, use)}%` } as CSSProperties} /></div>
            <span className="val">{use.toFixed(0)}%</span>
          </div>
        )
      })}
    </div>
  )
}

export function DevicesDown() {
  const o = useOverview().data
  if (!o) return null
  if (o.down.length === 0) return <p className="dim widget-empty">All devices are responding.</p>
  return (
    <div className="tbl"><table><tbody>
      {o.down.map(d => <tr key={d.id}><td><Link to={`/devices/${d.id}`}>{deviceName(d)}</Link>{d.status_reason && <span className="down-reason">{d.status_reason}</span>}</td><td className="nw"><DeviceStatus device={d} /></td></tr>)}
    </tbody></table></div>
  )
}
