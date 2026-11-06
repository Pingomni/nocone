// One person's display choices, applied across the app. Times are written with toLocale*String
// in many places, so those are given the chosen timezone and clock here, once, rather than at
// each of them; a call that names its own timezone keeps it.

export interface SavedView { name: string; state: Record<string, unknown> }
export interface Preferences {
  tz: string
  clock: '' | '12' | '24'
  units: '' | 'bits' | 'bytes'
  start_page: string
  views: Record<string, SavedView[]>
}

export const EMPTY_PREFERENCES: Preferences = { tz: '', clock: '', units: '', start_page: '', views: {} }

let current: Preferences = EMPTY_PREFERENCES

type LocaleMethod = (this: Date, locales?: string | string[], options?: Intl.DateTimeFormatOptions) => string
const original = {
  toLocaleString: Date.prototype.toLocaleString as LocaleMethod,
  toLocaleDateString: Date.prototype.toLocaleDateString as LocaleMethod,
  toLocaleTimeString: Date.prototype.toLocaleTimeString as LocaleMethod,
}

function withChoices(options?: Intl.DateTimeFormatOptions): Intl.DateTimeFormatOptions | undefined {
  if (!current.tz && !current.clock) return options
  const out: Intl.DateTimeFormatOptions = { ...options }
  if (current.tz && !out.timeZone) out.timeZone = current.tz
  if (current.clock && out.hour12 === undefined && !out.hourCycle) out.hour12 = current.clock === '12'
  return out
}

for (const name of Object.keys(original) as (keyof typeof original)[]) {
  const fn = original[name]
  ;(Date.prototype as unknown as Record<string, LocaleMethod>)[name] = function (this: Date, locales?: string | string[], options?: Intl.DateTimeFormatOptions) {
    return fn.call(this, locales, withChoices(options))
  }
}

export function applyPreferences(p: Preferences) {
  current = { ...EMPTY_PREFERENCES, ...p, views: p.views ?? {} }
}

export const preferences = () => current

/** The parts of a time as the person reads it, in their chosen timezone. */
export function zoned(d: Date): { month: number; day: number; hours: number; minutes: number; seconds: number } {
  if (!current.tz) return { month: d.getMonth(), day: d.getDate(), hours: d.getHours(), minutes: d.getMinutes(), seconds: d.getSeconds() }
  const parts = Object.fromEntries(new Intl.DateTimeFormat('en-US', { timeZone: current.tz, hourCycle: 'h23', month: 'numeric', day: 'numeric', hour: 'numeric', minute: 'numeric', second: 'numeric' })
    .formatToParts(d).map(p => [p.type, Number(p.value)]))
  return { month: parts.month - 1, day: parts.day, hours: parts.hour % 24, minutes: parts.minute, seconds: parts.second }
}

/** Whether traffic is shown in bytes a second. */
export const inBytes = () => current.units === 'bytes'

/** Set once the start page has opened in this tab; cleared on signing out. */
export const STARTED = 'nocone-start-page-opened'
