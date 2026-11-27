import { useQueries, useQuery } from '@tanstack/react-query'
import { useState } from 'react'
import { Link } from 'react-router-dom'
import { Sparkline } from '../charts/Sparkline'
import { Status } from '../components/ui'
import { api } from '../lib/api'
import type { Entity, Port, RangeResult } from '../lib/types'
import { historyPath } from '../charts/history'
import { healthGroups, valueText } from './health'
import { readingHistoryPath } from './readingHistory'

// Past this many readings the little graphs are left out, so a chassis with hundreds of sensors
// still opens at once. The values are all shown either way.
const MAX_SPARKLINES = 120
// How many readings one request for history may name.
const BATCH = 12

const format = valueText

type Tone = 'good' | 'warning' | 'critical' | 'off'

// How a reading stands: by its state, or by where it sits against its limits.
function level(e: Entity): Tone {
  if (e.ignored || e.event === 'ignore') return 'off'
  if (e.state === 'critical' || e.event === 'alert') return 'critical'
  if (e.state === 'warning' || e.event === 'warning') return 'warning'
  return e.state === 'ok' || e.event === 'ok' ? 'good' : 'off'
}

function useGraph(deviceId: string, entityId: string, show: boolean) {
  return useQuery({
    queryKey: ['entity-spark', deviceId, entityId],
    enabled: show,
    refetchInterval: 120_000,
    queryFn: () => api.get<RangeResult>(`/devices/${deviceId}/metrics?kind=entity&entity=${entityId}&range=24h`),
  })
}

// The last day of many readings, asked for a dozen at a time instead of one request each.
function useGraphs(deviceId: string, ids: string[]): Map<string, RangeResult> {
  const chunks: string[][] = []
  for (let i = 0; i < ids.length; i += BATCH) chunks.push(ids.slice(i, i + BATCH))
  const results = useQueries({
    queries: chunks.map(chunk => ({
      queryKey: ['entity-sparks', deviceId, chunk.join(',')],
      refetchInterval: 120_000,
      queryFn: () => api.get<RangeResult>(`/devices/${deviceId}/metrics?kind=entities&ids=${chunk.join(',')}&range=24h`),
    })),
  })
  const out = new Map<string, RangeResult>()
  results.forEach((result, c) => {
    // The series come back in the order they were asked for.
    result.data?.series.forEach((series, i) => {
      const id = chunks[c]?.[i]
      if (id) out.set(id, { times: result.data.times, series: [series] })
    })
  })
  return out
}

// One reading: its name, its last day and its value. It opens the reading's whole history, or the
// Health tab for something that only has a state and so nothing to draw.
function Row({ deviceId, entity, name, graph, spark, onOpen }: { deviceId: string; entity: Entity; name?: string; graph: RangeResult | undefined; spark: boolean; onOpen: () => void }) {
  const label = name ?? entity.name
  const inner = (
    <>
      <span className="health-name">{label}</span>
      {spark ? <Sparkline data={graph} label={`${entity.name}, last 24 hours`} /> : <span />}
      <span className={`health-value ${level(entity)}`}>{entity.value == null ? entity.state_text || '–' : format(entity.value, entity.unit)}</span>
    </>
  )
  if (entity.value == null) return <button type="button" className="health-row" onClick={onOpen} title={entity.name}>{inner}</button>
  return <Link className="health-row" to={readingHistoryPath(deviceId, entity)} title={`${entity.name}: open its history`}>{inner}</Link>
}

// What a transceiver's readings are called once the port they belong to is said above them.
const PORT_READINGS: [RegExp, string][] = [
  [/temp/i, 'Temperature'], [/volt/i, 'Voltage'], [/bias/i, 'Bias current'],
  [/(receive|rx|input)\b.*power|power.*\b(receive|rx|input)/i, 'RX power'], [/(transmit|tx|output)\b.*power|power.*\b(transmit|tx|output)/i, 'TX power'], [/wavelength/i, 'Wavelength'],
]
const READING_ORDER = ['Temperature', 'Voltage', 'Bias current', 'RX power', 'TX power', 'Wavelength']

function readingName(sensor: Entity, port: string): string {
  const rest = sensor.name.startsWith(`${port} `) ? sensor.name.slice(port.length + 1) : sensor.name
  for (const [pattern, name] of PORT_READINGS) if (pattern.test(rest)) return name
  return rest.charAt(0).toUpperCase() + rest.slice(1)
}

const byReading = (a: string, b: string) => {
  const x = READING_ORDER.indexOf(a)
  const y = READING_ORDER.indexOf(b)
  return (x < 0 ? 99 : x) - (y < 0 ? 99 : y) || a.localeCompare(b)
}

const COMPACT_KEY = 'nocone-port-sensors-compact'

// Each port's transceiver readings together, under the port's name: one line each with its last
// day and its value, or one line a port when there are many.
function PortSensors({ deviceId, sensors, ports, graphs, sparks, onOpenHealth }: { deviceId: string; sensors: Entity[]; ports: Port[]; graphs: Map<string, RangeResult>; sparks: boolean; onOpenHealth: () => void }) {
  const [compact, setCompact] = useState(() => {
    try { return localStorage.getItem(COMPACT_KEY) === '1' } catch { return false }
  })
  const choose = (next: boolean) => {
    setCompact(next)
    try { localStorage.setItem(COMPACT_KEY, next ? '1' : '0') } catch { /* it is asked again next time */ }
  }
  const byPort = new Map<string, { sensor: Entity; name: string }[]>()
  for (const sensor of sensors) {
    const port = sensor.attrs.port
    byPort.set(port, [...(byPort.get(port) ?? []), { sensor, name: readingName(sensor, port) }])
  }
  const groups = [...byPort].map(([port, rows]) => ({ port, rows: rows.sort((a, b) => byReading(a.name, b.name)) }))
    .sort((a, b) => a.port.localeCompare(b.port, undefined, { numeric: true }))
  const columns = [...new Set(groups.flatMap(g => g.rows.map(r => r.name)))].sort(byReading)
  // The unit is said once, in the column's heading, which leaves the cells room to fit a narrow panel.
  const unitOf = (column: string) => groups.flatMap(g => g.rows).find(r => r.name === column)?.sensor.unit ?? ''
  const linkOf = (port: string) => {
    const found = ports.find(p => p.name === port)
    return found ? `/devices/${deviceId}/ports/${found.id}?tab=sensors` : null
  }
  const PortName = ({ port }: { port: string }) => {
    const to = linkOf(port)
    return to ? <Link to={to}>{port}</Link> : <span>{port}</span>
  }
  return (
    <div className="health-group">
      <h3>Port sensors <span className="dim">{groups.length} {groups.length === 1 ? 'port' : 'ports'}</span>
        <button type="button" className="health-toggle" aria-pressed={compact} onClick={() => choose(!compact)}>{compact ? 'Show each reading' : 'Compact view'}</button>
      </h3>
      {compact ? (
        <div className="tbl health-matrix">
          <table>
            <thead><tr><th>Port</th>{columns.map(c => <th key={c} className="num">{c.replace(' power', '').replace(' current', '').replace('Temperature', 'Temp').replace('Voltage', 'Volt')}{unitOf(c) && <small> {unitOf(c)}</small>}</th>)}</tr></thead>
            <tbody>
              {groups.map(g => (
                <tr key={g.port}>
                  <td className="health-port"><PortName port={g.port} /></td>
                  {columns.map(c => {
                    const row = g.rows.find(r => r.name === c)
                    return <td key={c} className="num">{row ? <span className={`health-value ${level(row.sensor)}`} title={`${row.sensor.name}: ${row.sensor.value == null ? '–' : format(row.sensor.value, row.sensor.unit)}`}>{row.sensor.value == null ? '–' : format(row.sensor.value, '')}</span> : <span className="dim">–</span>}</td>
                  })}
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      ) : groups.map(g => (
        <div className="health-port-group" key={g.port}>
          <h4><PortName port={g.port} /></h4>
          {g.rows.map(({ sensor, name }) => <Row key={sensor.id} deviceId={deviceId} entity={sensor} name={name} graph={graphs.get(sensor.id)} spark={sparks && sensor.value != null} onOpen={onOpenHealth} />)}
        </div>
      ))}
    </div>
  )
}

const STORAGE_ROWS = 5
const SMALL_DISK = 64 * 1024 * 1024

/** The storage worth showing at a glance: mounts of the same disk merged into one row, small system
 * file systems left out unless they're filling up, and the fullest few first. */
function storageSummary(storage: Entity[]): { shown: { entity: Entity; also: string[] }[]; total: number } {
  const disks = new Map<string, { entity: Entity; also: string[] }>()
  for (const e of storage) {
    const size = Number(e.attrs?.total) || 0
    // Bind mounts of one file system report the same size and use, so they're one disk.
    const key = size > 0 ? `${size}|${(e.value ?? 0).toFixed(2)}` : e.id
    const disk = disks.get(key)
    if (!disk) disks.set(key, { entity: e, also: [] })
    else if (e.name.length < disk.entity.name.length) { disk.also.push(disk.entity.name); disk.entity = e } else disk.also.push(e.name)
  }
  const all = [...disks.values()]
  const worth = all.filter(({ entity }) => (entity.value ?? 0) >= 75 || !(Number(entity.attrs?.total) > 0 && Number(entity.attrs?.total) < SMALL_DISK))
  const shown = (worth.length ? worth : all).sort((a, b) => (b.entity.value ?? 0) - (a.entity.value ?? 0)).slice(0, STORAGE_ROWS)
  return { shown, total: storage.length }
}

function UseRow({ deviceId, entity, also = [] }: { deviceId: string; entity: Entity; also?: string[] }) {
  const graph = useGraph(deviceId, entity.id, true)
  const percent = Math.max(0, Math.min(100, entity.value ?? 0))
  const tone = percent >= 90 ? 'critical' : percent >= 75 ? 'warning' : 'good'
  const total = Number(entity.attrs?.total)
  return (
    <Link className="health-use" to={readingHistoryPath(deviceId, entity)} title={`${entity.name}: open its history`}>
      <span className="health-use-head"><span className="health-name" title={also.length ? `Also mounted at ${also.join(', ')}` : undefined}>{entity.name}{also.length > 0 && <small className="dim"> +{also.length}</small>}</span><span className="health-figure">{format(percent, '%')}{total > 0 && <small> of {sizeOf(total)}</small>}</span></span>
      <span className="health-use-body">
        <span className="use-bar" role="img" aria-label={`${Math.round(percent)}% used`}><i className={tone} style={{ width: `${percent}%` }} /></span>
        <Sparkline data={graph.data} label={`${entity.name}, last 24 hours`} />
      </span>
    </Link>
  )
}

function sizeOf(bytes: number) {
  const units = ['B', 'KB', 'MB', 'GB', 'TB', 'PB']
  let value = bytes
  let unit = 0
  while (value >= 1024 && unit < units.length - 1) {
    value /= 1024
    unit++
  }
  return `${value.toFixed(value >= 100 || unit === 0 ? 0 : 1)} ${units[unit]}`
}

export function HealthPanel({ deviceId, entities, ports = [], cpu, onOpenHealth }: { deviceId: string; entities: Entity[]; ports?: Port[]; cpu: RangeResult | undefined; onOpenHealth: () => void }) {
  const processors = entities.filter(e => e.kind === 'processor' && e.value != null)
  const memory = entities.filter(e => e.kind === 'memory' && e.value != null)
  const storage = entities.filter(e => e.kind === 'storage' && e.value != null)
  const sensors = entities.filter(e => e.kind === 'sensor')
  // A transceiver's readings belong with their port. The rest are the device's own.
  const onPorts = sensors.filter(e => e.attrs?.port)
  const own = entities.filter(e => !(e.kind === 'sensor' && e.attrs?.port))
  const others = entities.filter(e => (e.kind === 'status' || e.kind === 'power') && e.state && e.value == null)
  const problems = entities.filter(e => level(e) === 'critical' || level(e) === 'warning').length
  const groups = healthGroups(own).filter(g => g.items[0].kind === 'sensor')
  const graphed = [...onPorts, ...groups.flatMap(g => g.items)].filter(e => e.value != null)
  const sparks = graphed.length <= MAX_SPARKLINES
  const graphs = useGraphs(deviceId, sparks ? graphed.map(e => e.id) : [])
  if (!processors.length && !memory.length && !storage.length && !sensors.length && !others.length) {
    return <section className="panel"><h2 className="panel-title">Health</h2><p className="dim">This device hasn't reported any health data yet.</p></section>
  }
  const average = processors.length ? processors.reduce((sum, p) => sum + (p.value ?? 0), 0) / processors.length : null
  const busiest = processors.length ? Math.max(...processors.map(p => p.value ?? 0)) : null
  return (
    <section className="panel health-panel">
      <h2 className="panel-title">Health{problems > 0 ? <Status kind="critical">{problems === 1 ? '1 needs attention' : `${problems} need attention`}</Status> : <Status kind="good">All good</Status>}</h2>
      {average != null && (
        <div className="health-group">
          <h3>Processors <span className="dim">{processors.length}</span>{processors.length > 4 && <button type="button" className="health-toggle" onClick={onOpenHealth}>Each processor</button>}</h3>
          <Link className="health-use" to={historyPath('Processors', { src: `/devices/${deviceId}/metrics?kind=cpu`, unit: 'percent', area: true, yMax: 100 })} title="Processor use: open its history">
            <span className="health-use-head"><span className="health-name">Average</span><span className="health-figure">{format(average, '%')}<small> busiest {Math.round(busiest ?? 0)}%</small></span></span>
            <span className="health-use-body">
              <span className="use-bar" role="img" aria-label={`${Math.round(average)}% used`}><i className={average >= 90 ? 'critical' : average >= 75 ? 'warning' : 'good'} style={{ width: `${Math.min(100, average)}%` }} /></span>
              <Sparkline data={cpu} label="Average processor use, last 24 hours" />
            </span>
          </Link>
          {processors.length > 1 && processors.length <= 4 && processors.map(e => <Row key={e.id} deviceId={deviceId} entity={e} graph={undefined} spark={false} onOpen={onOpenHealth} />)}
        </div>
      )}
      {memory.length > 0 && <div className="health-group"><h3>Memory</h3>{memory.map(e => <UseRow key={e.id} deviceId={deviceId} entity={e} />)}</div>}
      {storage.length > 0 && (() => {
        const { shown, total } = storageSummary(storage)
        return (
          <div className="health-group">
            <h3>Storage <span className="dim">{total}</span>{shown.length < total && <button type="button" className="health-toggle" onClick={onOpenHealth}>All {total}</button>}</h3>
            {shown.map(({ entity, also }) => <UseRow key={entity.id} deviceId={deviceId} entity={entity} also={also} />)}
          </div>
        )
      })()}
      {others.length > 0 && <div className="health-group"><h3>Status</h3>{others.map(e => <Row key={e.id} deviceId={deviceId} entity={e} graph={undefined} spark={false} onOpen={onOpenHealth} />)}</div>}
      {onPorts.length > 0 && <PortSensors deviceId={deviceId} sensors={onPorts} ports={ports} graphs={graphs} sparks={sparks} onOpenHealth={onOpenHealth} />}
      {groups.map(({ label: name, items }) => (
        <div className="health-group" key={name}>
          <h3>{name} <span className="dim">{items.length}</span></h3>
          {items.map(e => <Row key={e.id} deviceId={deviceId} entity={e} graph={graphs.get(e.id)} spark={sparks && e.value != null} onOpen={onOpenHealth} />)}
        </div>
      ))}
    </section>
  )
}
