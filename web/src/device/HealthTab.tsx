import { Meter, Status } from '../components/ui'
import { agoShort } from '../lib/format'
import type { Entity } from '../lib/types'
import { healthGroups, statusItems, valueText, type HealthGroup } from './health'
import { PeriodRow } from './PeriodGraphs'
import { EVENT_STATUS } from './ReadingLimits'
import { Subnav, useSubsection } from './Subnav'

// More lines than this on one graph can't be told apart.
const MAX_LINES = 5
const MAX_ROWS = 12
const percent = (v: number) => `${Math.round(v)}%`

function StatusTable({ items }: { items: Entity[] }) {
  return (
    <div className="tbl">
      <table>
        <thead><tr><th>Name</th><th>State</th></tr></thead>
        <tbody>
          {items.map(e => (
            <tr key={e.id}>
              <td>{e.name}</td>
              <td><Status kind={e.state === 'ok' ? 'good' : e.state === 'warning' ? 'warning' : e.state === 'critical' ? 'critical' : 'off'}>{e.state_text || e.state}</Status></td>
            </tr>
          ))}
        </tbody>
      </table>
    </div>
  )
}

function ValueTable({ group }: { group: HealthGroup }) {
  const asPercent = group.unit === '%'
  return (
    <section className="period-row">
      <h2>All {group.label.toLowerCase()} <small>{group.items.length}</small></h2>
      <div className="tbl">
        <table>
          <thead><tr><th>Name</th><th className="num">Now</th>{asPercent && <th />}</tr></thead>
          <tbody>
            {group.items.map(e => (
              <tr key={e.id}>
                <td>{e.name}</td>
                <td className="num nw">{valueText(e.value ?? 0, e.unit)}</td>
                {asPercent && <td style={{ width: 200 }}><Meter percent={e.value ?? 0} /></td>}
              </tr>
            ))}
          </tbody>
        </table>
      </div>
    </section>
  )
}

function GroupOverview({ deviceId, group }: { deviceId: string; group: HealthGroup }) {
  // Sixteen processors drawn together is just noise, so they're shown as their average.
  if (group.key === 'processors') {
    return <PeriodRow title="Processors" path={`/devices/${deviceId}/metrics?kind=cpu`} fmt={percent} yMax={100} area note={`Average of ${group.items.length}`} />
  }
  const shown = group.items.slice(0, MAX_LINES)
  const asPercent = group.unit === '%'
  return (
    <PeriodRow
      title={group.label}
      path={`/devices/${deviceId}/metrics?kind=entities&ids=${shown.map(e => e.id).join(',')}`}
      fmt={v => valueText(v, group.unit)}
      unit="value"
      suffix={group.unit}
      yMax={asPercent ? 100 : undefined}
      fit={!asPercent}
      note={group.items.length > MAX_LINES ? `First ${MAX_LINES} of ${group.items.length}. Open ${group.label} for the rest.` : undefined}
    />
  )
}

function limitText(limits: Entity['limits'], unit: string) {
  const part = (v: number | null | undefined) => (v == null ? '–' : `${Math.round(v * 100) / 100}`)
  if (!limits || [limits.low, limits.warn_low, limits.warn_high, limits.high].every(v => v == null)) return '–'
  return `${part(limits.low)} / ${part(limits.warn_low)} / ${part(limits.warn_high)} / ${part(limits.high)} ${unit}`
}

// Every sensor with what applies to it, worst first.
function SensorTable({ sensors }: { sensors: Entity[] }) {
  const rank: Record<string, number> = { alert: 0, warning: 1, ok: 2, ignore: 3 }
  const list = [...sensors].sort((a, b) => (rank[a.event] ?? 9) - (rank[b.event] ?? 9) || a.class.localeCompare(b.class) || a.name.localeCompare(b.name))
  return (
    <section className="period-row">
      <h2>Sensors <small>{list.length}</small></h2>
      <div className="tbl"><table>
        <thead><tr><th>Description</th><th>Class</th><th>Limits <small className="dim">low / warn / warn / high</small></th><th className="num">Changed</th><th>Status</th><th className="num">Value</th></tr></thead>
        <tbody>
          {list.map(e => {
            const status = EVENT_STATUS[e.event]
            return (
              <tr key={e.id}>
                <td>{e.name}</td>
                <td className="dim">{e.class}</td>
                <td className="nw dim">{limitText(e.limits, e.unit)}</td>
                <td className="num nw">{e.event_changed_at ? agoShort(e.event_changed_at) : '–'}</td>
                <td>{status && <Status kind={status.kind}>{status.label}</Status>}</td>
                <td className="num nw">{valueText(e.value ?? 0, e.unit)}</td>
              </tr>
            )
          })}
        </tbody>
      </table></div>
    </section>
  )
}

const SERVICE_RANK: Record<string, number> = { critical: 0, warning: 1, ok: 2 }

function sinceText(unix: string | undefined) {
  if (!unix) return '–'
  const at = new Date(Number(unix) * 1000)
  return at.toLocaleString(undefined, { day: 'numeric', month: 'short', hour: '2-digit', minute: '2-digit' })
}

// A server's services, read from systemd over SNMP or from the agent: trouble first.
function ServiceTable({ services }: { services: Entity[] }) {
  const sorted = [...services].sort((a, b) => (SERVICE_RANK[a.state] ?? 3) - (SERVICE_RANK[b.state] ?? 3) || a.name.localeCompare(b.name))
  return (
    <div className="tbl"><table>
      <thead><tr><th>Service</th><th>State</th><th>Since</th><th className="num">Restarts</th><th>Last restart</th><th className="num">PID</th></tr></thead>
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

export function HealthTab({ deviceId, entities }: { deviceId: string; entities: Entity[] }) {
  const groups = healthGroups(entities)
  const statuses = statusItems(entities)
  const sensors = entities.filter(e => e.kind === 'sensor' && e.value != null)
  const services = entities.filter(e => e.kind === 'service')
  const servicesDown = services.filter(s => s.state !== 'ok')
  const items = [
    { key: 'overview', label: 'Overview' },
    ...(services.length ? [{ key: 'services', label: `Services (${services.length}${servicesDown.length ? `, ${servicesDown.length} down` : ''})` }] : []),
    ...(sensors.length ? [{ key: 'sensors', label: `Sensors (${sensors.length})` }] : []),
    ...groups.map(g => ({ key: g.key, label: g.label })),
    ...(statuses.length ? [{ key: 'status', label: 'Status' }] : []),
  ]
  const [active, open] = useSubsection(items)
  const group = groups.find(g => g.key === active)
  return (
    <>
      <Subnav label="Health sections" items={items} active={active} onOpen={open} />
      {active === 'overview' && (
        <>
          {groups.map(g => <GroupOverview key={g.key} deviceId={deviceId} group={g} />)}
          {services.length > 0 && (
            <section className="period-row">
              <h2>Services <small>{services.length - servicesDown.length} running{servicesDown.length ? `, ${servicesDown.length} not` : ''}</small></h2>
              {servicesDown.length ? <ServiceTable services={servicesDown} /> : <p className="dim">All {services.length} are running. Open Services for the list.</p>}
            </section>
          )}
          {statuses.length > 0 && <section className="period-row"><h2>Status</h2><StatusTable items={statuses} /></section>}
          {groups.length === 0 && statuses.length === 0 && services.length === 0 && <p className="dim">This device hasn't reported any health data yet.</p>}
        </>
      )}
      {group && group.key === 'processors' && <GroupOverview deviceId={deviceId} group={group} />}
      {group && group.key !== 'processors' && group.items.slice(0, MAX_ROWS).map(e => (
        <PeriodRow key={e.id} title={e.name} path={`/devices/${deviceId}/metrics?kind=entities&ids=${e.id}`} fmt={v => valueText(v, e.unit)} unit="value" suffix={e.unit} yMax={e.unit === '%' ? 100 : undefined} fit={e.unit !== '%'} />
      ))}
      {group && (group.key === 'processors' || group.items.length > MAX_ROWS) && <ValueTable group={group} />}
      {active === 'sensors' && <SensorTable sensors={sensors} />}
      {active === 'services' && <section className="period-row"><h2>Services</h2><ServiceTable services={services} /></section>}
      {active === 'status' && <section className="period-row"><h2>Status</h2><StatusTable items={statuses} /></section>}
    </>
  )
}
