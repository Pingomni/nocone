import { valueText } from '../device/health'
import { bits, count, duration } from '../lib/format'
import { packetRate } from '../lib/ports'

export type ChartUnit = 'bits' | 'percent' | 'ms' | 'seconds' | 'days' | 'pps' | 'persec' | 'bytes' | 'number' | 'value'

/** Where a chart's data comes from, so that it can open on a page of its own with all of its history. */
export interface ChartHistory {
  /** The API address of its data, without a time range. */
  src: string
  /** How to show its values. Worked out from the address if left out. */
  unit?: ChartUnit
  /** The reading's own unit, such as °C, for the unit "value". */
  suffix?: string
  /** Only these series, for data that holds several measures. */
  pick?: string[]
  mirror?: boolean
  area?: boolean
  fit?: boolean
  yMax?: number
}

const KIND_UNITS: Record<string, ChartUnit> = {
  traffic: 'bits', ipv6: 'bits', percent: 'percent', cpu: 'percent', availability: 'percent', ping_loss: 'percent',
  latency: 'ms', ping: 'ms', ping_jitter: 'ms', uptime: 'days', poll: 'seconds', unicast: 'pps', nonunicast: 'pps',
  pktsize: 'bytes', errors: 'persec', discards: 'persec', ethernet: 'persec', fdb: 'number',
}

export function unitOf(h: Pick<ChartHistory, 'src' | 'unit'>): ChartUnit {
  if (h.unit) return h.unit
  if (h.src.startsWith('/overview/')) return 'bits'
  return KIND_UNITS[/[?&]kind=([^&]+)/.exec(h.src)?.[1] ?? ''] ?? 'number'
}

export function unitFormat(unit: ChartUnit, suffix = ''): (v: number) => string {
  switch (unit) {
    case 'bits': return bits
    case 'percent': return v => `${v.toFixed(v >= 10 || v === 0 ? 0 : 1)}%`
    case 'ms': return v => `${v.toFixed(1)} ms`
    case 'seconds': return v => `${v.toFixed(2)} s`
    case 'days': return v => duration(v * 86400)
    case 'pps': return packetRate
    case 'persec': return v => `${v.toFixed(v >= 10 || v === 0 ? 0 : 2)}/s`
    case 'bytes': return v => `${Math.round(v)} B`
    case 'value': return v => valueText(v, suffix)
    default: return v => count(Math.round(v * 100) / 100)
  }
}

export function historyPath(title: string, h: ChartHistory): string {
  const params = new URLSearchParams({ src: h.src, title, unit: unitOf(h) })
  if (h.suffix) params.set('suffix', h.suffix)
  if (h.pick?.length) params.set('pick', h.pick.join('|'))
  if (h.mirror) params.set('mirror', '1')
  if (h.area) params.set('area', '1')
  if (h.fit) params.set('fit', '1')
  if (h.yMax != null) params.set('ymax', String(h.yMax))
  return `/graph?${params}`
}

/** Only data from these parts of the API can be opened from a link. */
export const validSource = (src: string) => /^\/(overview|devices|traces)\/[\w\-/?=&%.,]*$/.test(src) && !src.includes('..')
