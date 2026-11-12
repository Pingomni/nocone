import { History } from 'lucide-react'
import { Link } from 'react-router-dom'
import { historyPath } from '../charts/history'
import { Status } from '../components/ui'
import type { Entity } from '../lib/types'
import { valueText } from './health'
import { PeriodRow } from './PeriodGraphs'
import { EVENT_STATUS } from './ReadingLimits'

// What a port's sensors measure, by the unit they report in. Readings that share a unit are drawn
// on one graph, so a transceiver's receive and transmit power can be compared at a glance.
const MEASURES: Record<string, string> = { dBm: 'Optical power', '°C': 'Temperature', V: 'Voltage', mA: 'Laser bias current', A: 'Current', W: 'Power', '%': 'Level', RPM: 'Fan speed' }

const sourceOf = (deviceId: string, ids: string[]) => `/devices/${deviceId}/metrics?kind=entities&ids=${ids.join(',')}`

function limitText(limits: Entity['limits'], unit: string) {
  const part = (v: number | null | undefined) => (v == null ? '–' : `${Math.round(v * 100) / 100}`)
  if (!limits || [limits.low, limits.warn_low, limits.warn_high, limits.high].every(v => v == null)) return '–'
  return `${part(limits.low)} / ${part(limits.warn_low)} / ${part(limits.warn_high)} / ${part(limits.high)} ${unit}`
}

/** The link to one sensor's own page of history. */
export function SensorHistory({ deviceId, sensor }: { deviceId: string; sensor: Entity }) {
  return (
    <Link className="chart-history" to={historyPath(sensor.name, { src: sourceOf(deviceId, [sensor.id]), unit: 'value', suffix: sensor.unit, fit: sensor.unit !== '%' })} title="Open with its whole history">
      <History size={13} aria-hidden="true" /> History
    </Link>
  )
}

// A port's sensors: how each stands now, then graphs over four periods, with their history.
export function PortSensors({ deviceId, sensors, portName = '' }: { deviceId: string; sensors: Entity[]; portName?: string }) {
  // Under a graph the port's name is said already, so "sfp1 receive power" is just "Receive power".
  const short = (name: string) => {
    const rest = portName && name.startsWith(`${portName} `) ? name.slice(portName.length + 1) : name
    return rest.charAt(0).toUpperCase() + rest.slice(1)
  }
  const measured = sensors.filter(s => s.value != null)
  const groups = new Map<string, Entity[]>()
  for (const s of measured) groups.set(s.unit, [...(groups.get(s.unit) ?? []), s])
  if (sensors.length === 0) return <section className="panel"><p className="dim">This port reports no sensors.</p></section>
  return (
    <>
      <section className="period-row">
        <h2>Sensors <small>{sensors.length}</small></h2>
        <div className="tbl"><table>
          <thead><tr><th>Sensor</th><th className="num">Now</th><th>Limits <small className="dim">low / warn / warn / high</small></th><th>Status</th><th><span className="sr-only">History</span></th></tr></thead>
          <tbody>
            {sensors.map(s => {
              const status = EVENT_STATUS[s.event]
              return (
                <tr key={s.id}>
                  <td>{s.name}</td>
                  <td className="num nw">{s.value == null ? '–' : valueText(s.value, s.unit)}</td>
                  <td className="nw dim">{limitText(s.limits, s.unit)}</td>
                  <td>{status && <Status kind={status.kind}>{status.label}</Status>}</td>
                  <td className="num">{s.value != null && <SensorHistory deviceId={deviceId} sensor={s} />}</td>
                </tr>
              )
            })}
          </tbody>
        </table></div>
      </section>
      {[...groups].map(([unit, items]) => (
        <PeriodRow key={unit} title={items.length === 1 ? items[0].name : MEASURES[unit] ?? `Readings in ${unit || 'no unit'}`}
          note={items.length > 1 ? items.map(s => short(s.name)).join(' and ') : undefined} rename={short}
          path={sourceOf(deviceId, items.slice(0, 5).map(s => s.id))} fmt={v => valueText(v, unit)} unit="value" suffix={unit}
          yMax={unit === '%' ? 100 : undefined} fit={unit !== '%'} />
      ))}
    </>
  )
}
