// Sample data only. Seeded so every load draws the same picture.
const MIN = 60
export const END = Date.UTC(2026, 10, 2, 14, 30) / 1000
export const WEEK_POINTS = 7 * 24 * 60

function rng(seed: number) {
  let s = seed
  return () => (s = (s * 16807) % 2147483647) / 2147483647
}

export const times = Array.from({ length: WEEK_POINTS }, (_, i) => END - (WEEK_POINTS - 1 - i) * MIN)

function wave(seed: number, base: number, amp: number, noise: number, last: number): number[] {
  const r = rng(seed)
  let drift = 0
  const out = times.map(t => {
    const hour = ((t % 86400) / 3600 + 24) % 24
    drift = drift * 0.98 + (r() - 0.5) * noise
    return +(base + amp * Math.sin(((hour - 8) / 24) * 2 * Math.PI) + drift).toFixed(2)
  })
  out[out.length - 1] = last
  return out
}

export const trafficIn = wave(17, 212, 62, 7, 271.8)
export const trafficOut = wave(91, 118, 36, 5, 158.5)
export const cpuLon = wave(5, 46, 7, 1.2, 52)
export const cpuFra = wave(7, 31, 5, 1.2, 34)
export const cpuNyc = wave(11, 15, 4, 1, 17)

export const alertHours = ['16:00', '18:00', '20:00', '22:00', '00:00', '02:00', '04:00', '06:00', '08:00', '10:00', '12:00', '14:00']
export const alertsWarning = [6, 4, 3, 5, 7, 9, 12, 14, 11, 10, 8, 9]
export const alertsSerious = [2, 1, 1, 2, 2, 3, 4, 5, 3, 4, 2, 3]
export const alertsCritical = [0, 0, 1, 0, 1, 0, 2, 1, 0, 1, 1, 2]

export const sites = ['London', 'Frankfurt', 'New York', 'Singapore', 'São Paulo']
export const hoursOfDay = Array.from({ length: 24 }, (_, h) => String(h).padStart(2, '0'))
export const siteUse: [number, number, number][] = sites.flatMap((_, s) => {
  const r = rng(101 + s * 37)
  const peak = [14, 15, 19, 6, 18][s]
  const scale = [62, 55, 58, 66, 48][s]
  return hoursOfDay.map((_, h): [number, number, number] => {
    const dist = Math.min(Math.abs(h - peak), 24 - Math.abs(h - peak))
    return [h, s, Math.round(scale * (0.45 + 0.55 * Math.cos((dist / 12) * Math.PI / 1) ** 2) + r() * 14)]
  })
})

export type Status = 'good' | 'warning' | 'critical' | 'external'
export interface TopoNode { id: string; status: Status; note: string; x: number; y: number }
export const topoNodes: TopoNode[] = [
  { id: 'nyc-core-rtr-01', status: 'good', note: 'Up', x: 0, y: 0 },
  { id: 'lon-core-rtr-01', status: 'critical', note: 'BGP session down', x: 145, y: 0 },
  { id: 'fra-core-rtr-01', status: 'warning', note: 'High port use', x: 290, y: 0 },
  { id: 'sin-core-rtr-01', status: 'good', note: 'Up', x: 435, y: 0 },
  { id: 'HKG transit', status: 'external', note: 'Provider', x: 580, y: 0 },
  { id: 'gru-core-rtr-01', status: 'good', note: 'Up', x: 0, y: 135 },
  { id: 'MIA transit', status: 'external', note: 'Provider', x: 145, y: 135 },
  { id: 'fra-agg-01', status: 'good', note: 'Up', x: 290, y: 135 },
  { id: 'sin-agg-sw-01', status: 'good', note: 'Up', x: 400, y: 135 },
  { id: 'sin-agg-sw-02', status: 'critical', note: 'Device down', x: 530, y: 135 },
  { id: 'gru-dist-sw-04', status: 'critical', note: 'Device down', x: 0, y: 270 },
]
export const topoEdges: { a: string; b: string; label: string; down?: boolean }[] = [
  { a: 'nyc-core-rtr-01', b: 'lon-core-rtr-01', label: '71%' },
  { a: 'lon-core-rtr-01', b: 'fra-core-rtr-01', label: '75%' },
  { a: 'fra-core-rtr-01', b: 'sin-core-rtr-01', label: '44%' },
  { a: 'sin-core-rtr-01', b: 'HKG transit', label: '72%' },
  { a: 'nyc-core-rtr-01', b: 'gru-core-rtr-01', label: '39%' },
  { a: 'gru-core-rtr-01', b: 'MIA transit', label: '66%' },
  { a: 'fra-core-rtr-01', b: 'fra-agg-01', label: '82%' },
  { a: 'sin-core-rtr-01', b: 'sin-agg-sw-01', label: '31%' },
  { a: 'sin-core-rtr-01', b: 'sin-agg-sw-02', label: 'Down', down: true },
  { a: 'gru-core-rtr-01', b: 'gru-dist-sw-04', label: 'Down', down: true },
]
