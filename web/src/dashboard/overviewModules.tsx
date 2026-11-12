import { useContext, type CSSProperties } from 'react'
import { Link } from 'react-router-dom'
import { historyPath } from '../charts/history'
import type { Range } from '../charts/RangeSelect'
import { AttentionList, attentionCounts, groupAlerts } from '../components/Attention'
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
  { value: o.devices_up, color: 'var(--good)', label: 'up', to: '/devices?status=up' },
  { value: o.devices_total - o.devices_up - o.devices_unreachable, color: 'var(--warning)', label: 'not answering or waiting', to: '/devices?status=waiting' },
  { value: o.devices_unreachable, color: 'var(--critical)', label: 'down', to: '/devices?status=down' },
]

const portParts = (o: Overview): RingPart[] => [
  { value: o.ports_up, color: 'var(--good)', label: 'up', to: '/ports?state=up' },
  { value: o.ports_down, color: 'var(--serious)', label: 'down', to: '/ports?state=down' },
  { value: o.ports_total - o.ports_up - o.ports_down, color: 'var(--neutral)', label: 'disabled', to: '/ports?state=disabled' },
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
  return <Tile className="" label="Devices up" value={<CountUp value={o.devices_up} format={whole} />} visual={<Ring parts={deviceParts(o)} />} detail={`${count(o.devices_down)} down of ${count(o.devices_total)}`} />
}

export function PortsTile() {
  const o = useOverview().data
  if (!o) return null
  return <Tile className="" label="Ports up" value={o.ports_total ? <CountUp value={(o.ports_up / o.ports_total) * 100} format={percent} /> : '–'} visual={<Ring parts={portParts(o)} />} detail={`${count(o.ports_down)} down of ${count(o.ports_total)}`} />
}

export function AlertsTile() {
  const firing = useAlerts().data ?? []
  const critical = firing.filter(a => a.severity === 'critical').length
  const serious = firing.filter(a => a.severity === 'serious').length
  const worst = critical ? 'var(--critical)' : serious ? 'var(--serious)' : 'var(--warning)'
  return <Tile className="" label="Active alerts" value={<CountUp value={firing.length} format={whole} />} visual={<Ring pulse={firing.length ? worst : undefined} parts={firing.length ? [{ value: critical, color: 'var(--critical)', label: 'critical', to: '/alerts?severity=critical' }, { value: serious, color: 'var(--serious)', label: 'serious', to: '/alerts?severity=serious' }, { value: firing.length - critical - serious, color: 'var(--warning)', label: 'warning', to: '/alerts?severity=warning' }] : [{ value: 1, color: 'var(--good)', label: 'all clear' }]} />} detail={firing.length ? <SeverityCounts counts={[critical, serious, firing.length - critical - serious]} /> : 'Nothing needs attention'} />
}

// Counts by severity as colored dots, short enough for a tile, with the words for screen readers.
function SeverityCounts({ counts }: { counts: number[] }) {
  const names = ['critical', 'serious', 'warning']
  const words = counts.map((n, i) => `${count(n)} ${names[i]}`).join(', ')
  return (
    <span className="sev-counts" title={words} aria-label={words}>
      {counts.map((n, i) => n > 0 && <span key={names[i]} className={`sev-count ${names[i]}`} aria-hidden="true"><i />{count(n)} {names[i] === 'warning' ? 'warn' : names[i] === 'critical' ? 'crit' : 'ser'}</span>)}
    </span>
  )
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
      <div className="combo-cell">
        <Link className="combo-text" to="/devices">
          <span className="label">Devices up</span>
          <span className="combo-value"><CountUp value={o.devices_up} format={whole} /></span>
          <span className="combo-detail">{count(o.devices_down)} down of {count(o.devices_total)}</span>
        </Link>
        <span className="combo-ring"><Ring parts={deviceParts(o)} /></span>
      </div>
      <div className="combo-cell">
        <Link className="combo-text" to="/ports" title="Ports down are counted on devices that are up">
          <span className="label">Ports up</span>
          <span className="combo-value">{o.ports_total ? <CountUp value={(o.ports_up / o.ports_total) * 100} format={percent} /> : '–'}</span>
          <span className="combo-detail">{count(o.ports_down)} down of {count(o.ports_total)}</span>
        </Link>
        <span className="combo-ring"><Ring parts={portParts(o)} /></span>
      </div>
    </div>
  )
}

const ROLE_LABEL: Record<PortRole, string> = { uplink: 'Uplink', exchange: 'Exchange' }

// Shown only once some port's description matches, so a network without them has no empty box.
function RoleCell({ role, total, range }: { role: PortRole; total: RoleTraffic; range: Range }) {
  const label = ROLE_LABEL[role]
  const history = useLive<RangeResult>(['role-traffic', role, range], `/overview/role-traffic?role=${role}&range=${range}`, total.ports > 0)
  if (total.ports === 0) return null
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

// The answer to "is my network OK?" in one line, at the top of the list that explains it.
function AttentionSummary() {
  const o = useOverview().data
  const alerts = useAlerts().data ?? []
  const problems = useProblems().data ?? []
  if (!o) return null
  const health = healthOf(o, problems.filter(p => !p.acked_at), alerts.filter(a => !a.acked_at && !alertSilenced(a)))
  return (
    <div className={`attention-summary ${health.kind}`} role="status">
      <Status kind={health.kind}>{health.word}</Status>
      <strong>{health.title}</strong>
      {health.detail && <span className="dim">{health.detail}</span>}
    </div>
  )
}

// The overview lists what nobody has taken on yet. What was acknowledged is still wrong, so it is
// counted in a line underneath and kept in full on the alerts page.
export function AttentionModule() {
  const canAck = useContext(AckContext)
  const alerts = useAlerts().data ?? []
  const problems = useProblems().data ?? []
  const { all, handled } = attentionCounts(problems, alerts)
  const waiting = all - handled
  if (all === 0) return <AttentionSummary />
  return (
    <>
      <AttentionSummary />
      {waiting > 0 && <AttentionList problems={problems} alerts={alerts} canAck={canAck} limit={6} openOnly />}
      {(waiting > 6 || handled > 0) && (
        <p className="widget-more">
          {waiting > 6 && <Link className="btn small" to="/alerts">View all {count(waiting)}</Link>}
          {handled > 0 && <Link className="attention-handled" to="/alerts">{count(handled)} acknowledged and still open</Link>}
        </p>
      )}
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
