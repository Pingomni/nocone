import { Meter, Status } from '../components/ui'
import type { Entity } from '../lib/types'
import { healthGroups, statusItems, valueText, type HealthGroup } from './health'
import { PeriodRow } from './PeriodGraphs'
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
      yMax={asPercent ? 100 : undefined}
      fit={!asPercent}
      note={group.items.length > MAX_LINES ? `First ${MAX_LINES} of ${group.items.length}. Open ${group.label} for the rest.` : undefined}
    />
  )
}

export function HealthTab({ deviceId, entities }: { deviceId: string; entities: Entity[] }) {
  const groups = healthGroups(entities)
  const statuses = statusItems(entities)
  const items = [
    { key: 'overview', label: 'Overview' },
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
        <PeriodRow key={e.id} title={e.name} path={`/devices/${deviceId}/metrics?kind=entities&ids=${e.id}`} fmt={v => valueText(v, e.unit)} yMax={e.unit === '%' ? 100 : undefined} fit={e.unit !== '%'} />
      ))}
      {group && (group.key === 'processors' || group.items.length > MAX_ROWS) && <ValueTable group={group} />}
      {active === 'status' && <section className="period-row"><h2>Status</h2><StatusTable items={statuses} /></section>}
    </>
  )
}
