import { Meter, Status } from '../components/ui'
import { agoShort } from '../lib/format'
import type { Entity } from '../lib/types'
import { healthGroups, statusItems, valueText, type HealthGroup } from './health'
import { PeriodRow } from './PeriodGraphs'
import { EVENT_STATUS } from './ReadingLimits'
import { ReadingHistory } from './readingHistory'
import { Subnav, useSubsection } from './Subnav'

// More lines than this on one graph can't be told apart.
const MAX_LINES = 5
const MAX_ROWS = 12
const percent = (v: number) => `${Math.round(v)}%`

// What a status item says besides its state, such as a disk's model or when a battery was last
// replaced. Its type is already shown by the group it's in.
function details(e: Entity) {
  return Object.entries(e.attrs ?? {})
    .filter(([key, value]) => key !== 'type' && value)
    .map(([key, value]) => `${key.charAt(0).toUpperCase()}${key.slice(1).replaceAll('_', ' ')} ${value}`)
    .join(', ')
}

function StatusTable({ items }: { items: Entity[] }) {
  const withDetails = items.some(e => details(e))
  return (
    <div className="tbl">
      <table>
        <thead><tr><th>Name</th><th>State</th>{withDetails && <th>Details</th>}</tr></thead>
        <tbody>
          {items.map(e => (
            <tr key={e.id}>
              <td>{e.name}</td>
              <td><Status kind={e.state === 'ok' ? 'good' : e.state === 'warning' ? 'warning' : e.state === 'critical' ? 'critical' : 'off'}>{e.state_text || e.state}</Status></td>
              {withDetails && <td className="dim">{details(e)}</td>}
            </tr>
          ))}
        </tbody>
      </table>
    </div>
  )
}

function ValueTable({ deviceId, group }: { deviceId: string; group: HealthGroup }) {
  const asPercent = group.unit === '%'
  return (
    <section className="period-row">
      <h2>All {group.label.toLowerCase()} <small>{group.items.length}</small></h2>
      <div className="tbl">
        <table>
          <thead><tr><th>Name</th><th className="num">Now</th>{asPercent && <th />}<th><span className="sr-only">History</span></th></tr></thead>
          <tbody>
            {group.items.map(e => (
              <tr key={e.id}>
                <td>{e.name}</td>
                <td className="num nw">{valueText(e.value ?? 0, e.unit)}</td>
                {asPercent && <td style={{ width: 200 }}><Meter percent={e.value ?? 0} /></td>}
                <td className="num"><ReadingHistory deviceId={deviceId} reading={e} /></td>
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
function SensorTable({ deviceId, sensors }: { deviceId: string; sensors: Entity[] }) {
  const rank: Record<string, number> = { alert: 0, warning: 1, ok: 2, ignore: 3 }
  const list = [...sensors].sort((a, b) => (rank[a.event] ?? 9) - (rank[b.event] ?? 9) || a.class.localeCompare(b.class) || a.name.localeCompare(b.name))
  return (
    <section className="period-row">
      <h2>Sensors <small>{list.length}</small></h2>
      <div className="tbl"><table>
        <thead><tr><th>Description</th><th>Class</th><th>Limits <small className="dim">low / warn / warn / high</small></th><th className="num">Changed</th><th>Status</th><th className="num">Value</th><th><span className="sr-only">History</span></th></tr></thead>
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
                <td className="num"><ReadingHistory deviceId={deviceId} reading={e} /></td>
              </tr>
            )
          })}
        </tbody>
      </table></div>
    </section>
  )
}

export function HealthTab({ deviceId, entities }: { deviceId: string; entities: Entity[] }) {
  const groups = healthGroups(entities)
  const statuses = statusItems(entities)
  const sensors = entities.filter(e => e.kind === 'sensor' && e.value != null)
  const items = [
    { key: 'overview', label: 'Overview' },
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
          {statuses.length > 0 && <section className="period-row"><h2>Status</h2><StatusTable items={statuses} /></section>}
          {groups.length === 0 && statuses.length === 0 && <p className="dim">This device hasn't reported any health data yet.</p>}
        </>
      )}
      {group && group.key === 'processors' && <GroupOverview deviceId={deviceId} group={group} />}
      {group && group.key !== 'processors' && group.items.slice(0, MAX_ROWS).map(e => (
        <PeriodRow key={e.id} title={e.name} path={`/devices/${deviceId}/metrics?kind=entities&ids=${e.id}`} fmt={v => valueText(v, e.unit)} unit="value" suffix={e.unit} yMax={e.unit === '%' ? 100 : undefined} fit={e.unit !== '%'} />
      ))}
      {group && (group.key === 'processors' || group.items.length > MAX_ROWS) && <ValueTable deviceId={deviceId} group={group} />}
      {active === 'sensors' && <SensorTable deviceId={deviceId} sensors={sensors} />}
      {active === 'status' && <section className="period-row"><h2>Status</h2><StatusTable items={statuses} /></section>}
    </>
  )
}
