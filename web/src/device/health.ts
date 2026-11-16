import type { Entity } from '../lib/types'

const SENSOR_GROUPS: Record<string, string> = { '°C': 'Temperature', V: 'Voltage', A: 'Current', mA: 'Current', W: 'Power', RPM: 'Fans', rpm: 'Fans', Hz: 'Frequency', MHz: 'Frequency', dBm: 'Optical power', '%': 'Humidity' }

export interface HealthGroup {
  key: string
  label: string
  items: Entity[]
  unit: string
}

function slug(text: string) {
  return text.toLowerCase().replaceAll(/[^a-z0-9]+/g, '-')
}

// Sensors are split by what they measure, so a graph never mixes units.
export function healthGroups(entities: Entity[]): HealthGroup[] {
  const out: HealthGroup[] = []
  const add = (label: string, items: Entity[]) => {
    if (items.length) out.push({ key: slug(label), label, items, unit: items[0].unit })
  }
  const withValue = (kind: string) => entities.filter(e => e.kind === kind && e.value != null)
  add('Processors', withValue('processor'))
  add('Memory', withValue('memory'))
  add('Storage', withValue('storage'))
  const sensors = new Map<string, Entity[]>()
  for (const e of entities.filter(e => e.kind === 'sensor' && e.value != null)) {
    const label = SENSOR_GROUPS[e.unit] ?? (e.unit ? `Sensors (${e.unit})` : 'Sensors')
    sensors.set(label, [...(sensors.get(label) ?? []), e])
  }
  for (const [label, items] of sensors) add(label, items)
  add('Custom metrics', withValue('custom'))
  for (const kind of ['power', 'load', 'diskio', 'printer_supply']) add(kind === 'diskio' ? 'Disk activity' : kind === 'printer_supply' ? 'Printer supplies' : kind.charAt(0).toUpperCase() + kind.slice(1), withValue(kind))
  return out
}

export function statusItems(entities: Entity[]): Entity[] {
  return entities.filter(e => ['status', 'sensor', 'power'].includes(e.kind) && e.value == null && e.state)
}

export function valueText(value: number, unit: string): string {
  const digits = Math.abs(value) >= 100 || Number.isInteger(value) ? 0 : 1
  const number = value.toLocaleString('en-US', { maximumFractionDigits: digits })
  return unit === '%' || unit === '°C' ? `${number}${unit}` : `${number} ${unit}`.trim()
}
