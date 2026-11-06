import type { Duty } from './types'

export const DAYS = ['Mon', 'Tue', 'Wed', 'Thu', 'Fri', 'Sat', 'Sun']
export const DAY_NAMES = ['Monday', 'Tuesday', 'Wednesday', 'Thursday', 'Friday', 'Saturday', 'Sunday']

function zones(): string[] {
  try {
    return (Intl as unknown as { supportedValuesOf: (k: string) => string[] }).supportedValuesOf('timeZone')
  } catch {
    return ['UTC']
  }
}
export const ZONES = zones()
export const localZone = () => Intl.DateTimeFormat().resolvedOptions().timeZone || 'UTC'

/** "Mon–Fri 08:00–18:00, Sat 10:00–14:00 (Europe/Tirane)", for lists. */
export function describeDuty(duty: Duty | null | undefined): string {
  if (!duty) return 'Always'
  const days = (list: number[]) => {
    const sorted = [...list].sort()
    const runs: string[] = []
    for (let i = 0; i < sorted.length; i++) {
      let j = i
      while (j + 1 < sorted.length && sorted[j + 1] === sorted[j] + 1) j++
      runs.push(j - i >= 2 ? `${DAYS[sorted[i] - 1]}–${DAYS[sorted[j] - 1]}` : sorted.slice(i, j + 1).map(d => DAYS[d - 1]).join(', '))
      i = j
    }
    return runs.join(', ')
  }
  return duty.windows.map(w => `${days(w.days)} ${w.from === w.to ? 'all day' : `${w.from}–${w.to}`}`).join('; ') + ` (${duty.tz})`
}
