import { useQuery } from '@tanstack/react-query'
import { Sparkline } from '../charts/Sparkline'
import { Status } from '../components/ui'
import { api } from '../lib/api'
import type { Entity, RangeResult } from '../lib/types'

const SENSOR_GROUPS: Record<string, string> = { '°C': 'Temperature', V: 'Voltage', A: 'Current', W: 'Power', RPM: 'Fans', rpm: 'Fans', Hz: 'Frequency', MHz: 'Frequency', dBm: 'Optical power', '%': 'Humidity' }

// Graphs are fetched per item, so a device with very many sensors only draws the first ones.
const MAX_SPARKLINES = 16

function format(value: number, unit: string) {
  const digits = Math.abs(value) >= 100 || Number.isInteger(value) ? 0 : 1
  const number = value.toLocaleString('en-US', { maximumFractionDigits: digits })
  return unit === '%' || unit === '°C' ? `${number}${unit}` : `${number} ${unit}`.trim()
}

function level(e: Entity): 'good' | 'warning' | 'critical' | 'off' {
  if (e.state === 'critical') return 'critical'
  if (e.state === 'warning') return 'warning'
  return e.state === 'ok' ? 'good' : 'off'
}

function useGraph(deviceId: string, entityId: string, show: boolean) {
  return useQuery({
    queryKey: ['entity-spark', deviceId, entityId],
    enabled: show,
    refetchInterval: 120_000,
    queryFn: () => api.get<RangeResult>(`/devices/${deviceId}/metrics?kind=entity&entity=${entityId}&range=24h`),
  })
}

function Row({ deviceId, entity, spark, onOpen }: { deviceId: string; entity: Entity; spark: boolean; onOpen: () => void }) {
  const graph = useGraph(deviceId, entity.id, spark)
  const state = level(entity)
  return (
    <button type="button" className="health-row" onClick={onOpen}>
      <span className="health-name">{entity.name}</span>
      {spark ? <Sparkline data={graph.data} label={`${entity.name}, last 24 hours`} /> : <span />}
      <span className={`health-value ${state}`}>{entity.value == null ? entity.state_text || '–' : format(entity.value, entity.unit)}</span>
    </button>
  )
}

function UseRow({ deviceId, entity, onOpen }: { deviceId: string; entity: Entity; onOpen: () => void }) {
  const graph = useGraph(deviceId, entity.id, true)
  const percent = Math.max(0, Math.min(100, entity.value ?? 0))
  const tone = percent >= 90 ? 'critical' : percent >= 75 ? 'warning' : 'good'
  const total = Number(entity.attrs?.total)
  return (
    <button type="button" className="health-use" onClick={onOpen}>
      <span className="health-use-head"><span className="health-name">{entity.name}</span><span className="health-figure">{format(percent, '%')}{total > 0 && <small> of {sizeOf(total)}</small>}</span></span>
      <span className="health-use-body">
        <span className="use-bar" role="img" aria-label={`${Math.round(percent)}% used`}><i className={tone} style={{ width: `${percent}%` }} /></span>
        <Sparkline data={graph.data} label={`${entity.name}, last 24 hours`} />
      </span>
    </button>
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

export function HealthPanel({ deviceId, entities, cpu, onOpenHealth }: { deviceId: string; entities: Entity[]; cpu: RangeResult | undefined; onOpenHealth: () => void }) {
  const processors = entities.filter(e => e.kind === 'processor' && e.value != null)
  const memory = entities.filter(e => e.kind === 'memory' && e.value != null)
  const storage = entities.filter(e => e.kind === 'storage' && e.value != null)
  const sensors = entities.filter(e => e.kind === 'sensor')
  const others = entities.filter(e => (e.kind === 'status' || e.kind === 'power') && e.state)
  const problems = entities.filter(e => e.state === 'critical' || e.state === 'warning').length
  const groups = new Map<string, Entity[]>()
  for (const sensor of sensors) {
    const name = SENSOR_GROUPS[sensor.unit] ?? 'Sensors'
    groups.set(name, [...(groups.get(name) ?? []), sensor])
  }
  let sparkLeft = MAX_SPARKLINES
  const nextSpark = () => sparkLeft-- > 0
  if (!processors.length && !memory.length && !storage.length && !sensors.length && !others.length) {
    return <section className="panel"><h2 className="panel-title">Health</h2><p className="dim">This device hasn't reported any health data yet.</p></section>
  }
  const average = processors.length ? processors.reduce((sum, p) => sum + (p.value ?? 0), 0) / processors.length : null
  const busiest = processors.length ? Math.max(...processors.map(p => p.value ?? 0)) : null
  return (
    <section className="panel">
      <h2 className="panel-title">Health{problems > 0 ? <Status kind="critical">{problems === 1 ? '1 needs attention' : `${problems} need attention`}</Status> : <Status kind="good">All good</Status>}</h2>
      {average != null && (
        <div className="health-group">
          <h3>Processors <span className="dim">{processors.length}</span></h3>
          <button type="button" className="health-use" onClick={onOpenHealth}>
            <span className="health-use-head"><span className="health-name">Average</span><span className="health-figure">{format(average, '%')}<small> busiest {Math.round(busiest ?? 0)}%</small></span></span>
            <span className="health-use-body">
              <span className="use-bar" role="img" aria-label={`${Math.round(average)}% used`}><i className={average >= 90 ? 'critical' : average >= 75 ? 'warning' : 'good'} style={{ width: `${Math.min(100, average)}%` }} /></span>
              <Sparkline data={cpu} label="Average processor use, last 24 hours" />
            </span>
          </button>
        </div>
      )}
      {memory.length > 0 && <div className="health-group"><h3>Memory</h3>{memory.map(e => <UseRow key={e.id} deviceId={deviceId} entity={e} onOpen={onOpenHealth} />)}</div>}
      {storage.length > 0 && <div className="health-group"><h3>Storage</h3>{storage.map(e => <UseRow key={e.id} deviceId={deviceId} entity={e} onOpen={onOpenHealth} />)}</div>}
      {[...groups.entries()].map(([name, items]) => (
        <div className="health-group" key={name}>
          <h3>{name}</h3>
          {items.map(e => <Row key={e.id} deviceId={deviceId} entity={e} spark={e.value != null && nextSpark()} onOpen={onOpenHealth} />)}
        </div>
      ))}
      {others.length > 0 && <div className="health-group"><h3>Status</h3>{others.map(e => <Row key={e.id} deviceId={deviceId} entity={e} spark={false} onOpen={onOpenHealth} />)}</div>}
    </section>
  )
}
