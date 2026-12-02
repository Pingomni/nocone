import type { Entity } from '../lib/types'

// What a device is for decides what its page leads with. A switch or router leads with its ports,
// which is the page's standard shape. A UPS leads with its battery, a printer with its supplies,
// a tape library with its drives and cartridges.
export type DeviceRole = 'ups' | 'printer' | 'tape' | null

const sub = (e: Entity) => e.attrs?.type ?? ''
const live = (entities: Entity[]) => entities.filter(e => !e.ignored)

export function deviceRole(entities: Entity[]): DeviceRole {
  const list = live(entities)
  if (list.some(e => e.kind === 'printer_supply') || list.some(e => e.kind === 'status' && sub(e) === 'printer')) return 'printer'
  const ups = upsReadings(list)
  if (ups.charge || ups.runtime) return 'ups'
  if (list.some(e => e.kind === 'status' && (sub(e) === 'library' || sub(e) === 'tape drive'))) return 'tape'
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
  /** What the battery holds, in the units it's sold by. Each is undefined when the UPS doesn't say. */
  energy: UpsEnergy
}

export interface UpsEnergy {
  /** The battery's capacity in amp-hours, as the UPS reports it. */
  capacityAh?: Entity
  nominalVolts?: number
  /** Capacity as energy: amp-hours times the battery's nominal voltage. */
  capacityWh?: number
  /** That, scaled by the charge now. */
  storedWh?: number
  /** What the load draws now, in watts, and whether the UPS measured it or it was worked out. */
  watts?: number
  wattsFrom?: 'measured' | 'load and rating'
  /** Apparent power now, in volt-amps: measured, or output volts times amps. */
  voltAmps?: number
  voltAmpsFrom?: 'measured' | 'volts times amps'
  ratedVA?: number
  ratedW?: number
  /** Runtime left times what the load draws: the energy the battery can still deliver at this load. */
  deliverableWh?: number
  /** The same from apparent power, for a UPS that doesn't measure watts. */
  deliverableVAh?: number
}

const num = (text: string | undefined) => {
  const n = Number.parseFloat(text ?? '')
  return Number.isFinite(n) && n > 0 ? n : undefined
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
  const runtime = minutes.find(e => e !== onBatteryFor && /left|remain|runtime/i.test(e.name)) ?? minutes.find(e => e !== onBatteryFor)
  const loads = percents.filter(e => /load/i.test(e.name))
  const output = electrical.filter(e => OUTPUT.test(e.name))

  // Ratings and the battery's nominal voltage come as details of other readings.
  const detail = (key: string) => list.map(e => num(e.attrs?.[key])).find(v => v != null)
  const energy: UpsEnergy = { capacityAh: sensors.find(e => e.unit === 'Ah'), nominalVolts: detail('nominal_voltage'), ratedVA: detail('rated_va'), ratedW: detail('rated_w') }
  if (energy.capacityAh?.value && energy.nominalVolts) {
    energy.capacityWh = energy.capacityAh.value * energy.nominalVolts
    if (charge?.value != null) energy.storedWh = (energy.capacityWh * charge.value) / 100
  }
  const sum = (unit: string) => {
    const found = output.filter(e => e.unit === unit && (e.value ?? 0) > 0)
    return found.length ? found.reduce((total, e) => total + (e.value ?? 0), 0) : undefined
  }
  const load = loads.length ? Math.max(...loads.map(e => e.value ?? 0)) : undefined
  energy.watts = sum('W')
  if (energy.watts) energy.wattsFrom = 'measured'
  else if (load && energy.ratedW) { energy.watts = (energy.ratedW * load) / 100; energy.wattsFrom = 'load and rating' }
  energy.voltAmps = sum('VA')
  if (energy.voltAmps) energy.voltAmpsFrom = 'measured'
  else {
    // One phase only: with three, volts times amps of one line isn't the whole.
    const volts = output.filter(e => e.unit === 'V'), amps = output.filter(e => e.unit === 'A')
    if (volts.length === 1 && amps.length === 1 && volts[0].value && amps[0].value) { energy.voltAmps = volts[0].value * amps[0].value; energy.voltAmpsFrom = 'volts times amps' }
  }
  if (runtime?.value && energy.watts) energy.deliverableWh = (energy.watts * runtime.value) / 60
  else if (runtime?.value && energy.voltAmps) energy.deliverableVAh = (energy.voltAmps * runtime.value) / 60

  return {
    charge,
    energy,
    runtime,
    onBatteryFor,
    loads,
    input: electrical.filter(e => INPUT.test(e.name)),
    output,
    battery: sensors.filter(e => BATTERY.test(e.name) && ['V', '°C', 'A'].includes(e.unit)),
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

export interface TapeReadings {
  library?: Entity
  drives: Entity[]
  cleaning: Entity[]
  robots: Entity[]
  modules: Entity[]
  /** The enclosure, SCSI controllers and the I/O station door. */
  others: Entity[]
  logical: Entity[]
  /** One for each slot of the I/O station, saying whether it's open to the operator. */
  ioDoors: Entity[]
  fcPorts: Entity[]
  driveLinks: Entity[]
  power: Entity[]
  network: Entity[]
  settings?: Entity
  /** Places a cartridge can be kept: slots and magazines, without drives and the I/O station. */
  slots: Entity[]
  ioSlots: Entity[]
  /** Every place that holds a cartridge now, wherever it is. */
  cartridges: Entity[]
  cleaners: Entity[]
  /** Anything not OK, worst first. */
  faults: Entity[]
}

const holds = (e: Entity) => e.attrs?.media === 'present'

export function tapeReadings(entities: Entity[]): TapeReadings {
  const list = live(entities)
  const status = (type: string) => list.filter(e => e.kind === 'status' && sub(e) === type).sort((a, b) => a.name.localeCompare(b.name, undefined, { numeric: true }))
  const places = list.filter(e => e.kind === 'tape_slot').sort((a, b) => a.name.localeCompare(b.name, undefined, { numeric: true }))
  const cartridges = places.filter(holds)
  // An enclosure that doesn't say whether it was opened, and a controller that only repeats a drive, add nothing.
  const driveNames = new Set(status('tape drive').map(e => e.name))
  const others = [...status('enclosure').filter(e => !/^(unknown|other)$/i.test(e.state_text)), ...status('scsi controller').filter(e => !driveNames.has(e.name))]
  const parts = [...others, ...status('i/o station'), ...status('library'), ...status('tape drive'), ...status('robot'), ...status('module'), ...status('fc port'), ...status('power supply'), ...status('drive cleaning')]
  const rank = { critical: 0, warning: 1, ok: 2, '': 3 }
  return {
    library: status('library')[0],
    drives: status('tape drive'),
    cleaning: status('drive cleaning'),
    robots: status('robot'),
    modules: status('module'),
    others,
    logical: status('logical library'),
    ioDoors: status('i/o station'),
    fcPorts: status('fc port'),
    driveLinks: status('drive link'),
    power: status('power supply'),
    network: status('management port'),
    settings: status('library settings')[0],
    slots: places.filter(e => ['slot', 'magazine', 'shelf'].includes(e.attrs?.place ?? '')),
    ioSlots: places.filter(e => e.attrs?.place === 'I/O station'),
    cartridges,
    cleaners: cartridges.filter(e => e.attrs?.cleaner === 'yes' || /^CLN/i.test(e.attrs?.label ?? '')),
    faults: parts.filter(e => e.state === 'critical' || e.state === 'warning').sort((a, b) => rank[a.state] - rank[b.state]),
  }
}
