import type { Entity } from '../lib/types'

// What a device is for decides what its page leads with. A switch or router leads with its ports,
// which is the page's standard shape. A UPS leads with its battery, a printer with its supplies.
export type DeviceRole = 'ups' | 'printer' | null

const sub = (e: Entity) => e.attrs?.type ?? ''
const live = (entities: Entity[]) => entities.filter(e => !e.ignored)

export function deviceRole(entities: Entity[]): DeviceRole {
  const list = live(entities)
  if (list.some(e => e.kind === 'printer_supply') || list.some(e => e.kind === 'status' && sub(e) === 'printer')) return 'printer'
  const ups = upsReadings(list)
  if (ups.charge || ups.runtime) return 'ups'
  return null
}

export interface UpsReadings {
  charge?: Entity
  runtime?: Entity
  onBatteryFor?: Entity
  loads: Entity[]
  input: Entity[]
  output: Entity[]
  battery: Entity[]
  /** The status that says where the output is fed from. */
  source?: Entity
  statuses: Entity[]
  /** True when the UPS says it's feeding its load from the battery. */
  onBattery: boolean
}

const INPUT = /\b(input|mains|line|utility|bypass)\b/i
const OUTPUT = /\boutput\b/i
const BATTERY = /batter/i

// Makers name these readings in their own words, so they're found by what they measure and a word or
// two of the name rather than by any one profile's wording.
export function upsReadings(entities: Entity[]): UpsReadings {
  const list = live(entities)
  const percents = list.filter(e => e.kind === 'power' && e.unit === '%' && e.value != null)
  const sensors = list.filter(e => e.kind === 'sensor' && e.value != null)
  const minutes = sensors.filter(e => e.unit === 'min')
  const onBatteryFor = minutes.find(e => /on battery/i.test(e.name))
  const statuses = list.filter(e => e.kind === 'status' && e.state)
  const source = statuses.find(e => sub(e) === 'ups' && OUTPUT.test(e.name)) ?? statuses.find(e => sub(e) === 'ups' && !/last|transfer|switch/i.test(e.name))
  const charge = percents.find(e => /batter|charge|capacity/i.test(e.name) && !/load/i.test(e.name))
  const electrical = sensors.filter(e => ['V', 'A', 'W', 'Hz', 'VA'].includes(e.unit))
  return {
    charge,
    runtime: minutes.find(e => e !== onBatteryFor && /left|remain|runtime/i.test(e.name)) ?? minutes.find(e => e !== onBatteryFor),
    onBatteryFor,
    loads: percents.filter(e => /load/i.test(e.name)),
    input: electrical.filter(e => INPUT.test(e.name)),
    output: electrical.filter(e => OUTPUT.test(e.name)),
    battery: sensors.filter(e => BATTERY.test(e.name) && ['V', '°C'].includes(e.unit)),
    source,
    statuses: statuses.filter(e => e !== source),
    onBattery: !!source && /batter/i.test(source.state_text) && !/not on battery/i.test(source.state_text),
  }
}

export interface PrinterReadings {
  status?: Entity
  supplies: Entity[]
  /** The supply nearest empty, among those that say how full they are. */
  lowest?: Entity
  pages?: Entity
  alerts: Entity[]
  covers: Entity[]
}

export function printerReadings(entities: Entity[]): PrinterReadings {
  const list = live(entities)
  const supplies = list.filter(e => e.kind === 'printer_supply').sort((a, b) => supplyOrder(a) - supplyOrder(b) || a.name.localeCompare(b.name))
  const measured = supplies.filter(e => e.value != null && !isWaste(e))
  const pages = list.filter(e => e.kind === 'sensor' && e.unit === 'pages' && e.value != null)
  return {
    status: list.find(e => e.kind === 'status' && sub(e) === 'printer'),
    supplies,
    lowest: measured.length ? measured.reduce((a, b) => ((b.value ?? 0) < (a.value ?? 0) ? b : a)) : undefined,
    // A printer with several markers counts on each: the largest is the printer's own total.
    pages: pages.length ? pages.reduce((a, b) => ((b.value ?? 0) > (a.value ?? 0) ? b : a)) : undefined,
    alerts: list.filter(e => e.kind === 'status' && sub(e) === 'printer alert'),
    covers: list.filter(e => e.kind === 'status' && sub(e) === 'printer cover'),
  }
}

/** A waste container fills up as the others empty, so a high figure is the bad one. */
export const isWaste = (e: Entity) => /waste/i.test(e.name)

export type InkColor = 'black' | 'cyan' | 'magenta' | 'yellow' | 'other'

/** The ink a supply holds, from its name, in the languages printers most often use for it. */
export function inkColor(e: Entity): InkColor {
  const n = e.name.toLowerCase()
  if (isWaste(e)) return 'other'
  if (/\b(cyan|c[iy]an)\b/.test(n)) return 'cyan'
  if (/\bmagenta\b/.test(n)) return 'magenta'
  if (/\b(yellow|gelb|jaune|amarillo|giallo)\b/.test(n)) return 'yellow'
  if (/\b(black|schwarz|noir|negro|nero)\b|\bbk\b/.test(n)) return 'black'
  return 'other'
}

const ORDER: Record<InkColor, number> = { black: 0, cyan: 1, magenta: 2, yellow: 3, other: 4 }
const supplyOrder = (e: Entity) => (isWaste(e) ? 6 : /toner|ink|cartridge/i.test(e.name) ? ORDER[inkColor(e)] : 5)

/** How worrying a level is: supplies run down, a waste container fills up. */
export function supplyLevel(e: Entity): 'ok' | 'warning' | 'critical' | 'unknown' {
  if (e.value == null) return 'unknown'
  const left = isWaste(e) ? 100 - e.value : e.value
  return left <= 5 ? 'critical' : left <= 15 ? 'warning' : 'ok'
}
