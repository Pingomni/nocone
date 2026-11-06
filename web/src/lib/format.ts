import { inBytes } from './prefs'

// Traffic is in bits a second, or bytes a second for people who chose that.
export function bits(bps: number): string {
  const bytes = inBytes()
  const units = bytes ? ['B/s', 'KB/s', 'MB/s', 'GB/s', 'TB/s'] : ['bps', 'Kbps', 'Mbps', 'Gbps', 'Tbps']
  let value = bytes ? bps / 8 : bps
  let i = 0
  while (value >= 1000 && i < units.length - 1) {
    value /= 1000
    i++
  }
  return `${value >= 100 || i === 0 ? value.toFixed(0) : value.toFixed(1)} ${units[i]}`
}

// A link's speed stays in bits, as links are sold and labelled that way.
export function speed(bps: number): string {
  if (bps <= 0) return '–'
  const units = ['', 'K', 'M', 'G', 'T']
  let value = bps
  let i = 0
  while (value >= 1000 && i < units.length - 1) {
    value /= 1000
    i++
  }
  return `${value >= 100 || i === 0 ? value.toFixed(0) : value.toFixed(1)} ${units[i]}`.replace('.0 ', ' ')
}

export function duration(seconds: number): string {
  const d = Math.floor(seconds / 86400)
  const h = Math.floor((seconds % 86400) / 3600)
  const m = Math.floor((seconds % 3600) / 60)
  if (d > 0) return `${d} d ${h} h`
  if (h > 0) return `${h} h ${m} min`
  return `${m} min`
}

export function ago(iso: string | null): string {
  if (!iso) return 'Never'
  const seconds = Math.max(0, Math.round((Date.now() - new Date(iso).getTime()) / 1000))
  if (seconds < 60) return `${seconds} s ago`
  if (seconds < 3600) return `${Math.floor(seconds / 60)} min ago`
  const at = new Date(iso)
  const clock = at.toLocaleTimeString(undefined, { hour: '2-digit', minute: '2-digit' })
  if (seconds < 86400) return `${Math.floor(seconds / 3600)} h ago, ${clock}`
  return `${Math.floor(seconds / 86400)} d ago, ${at.toLocaleDateString(undefined, { month: 'short', day: 'numeric' })} ${clock}`
}

// Just how long ago, where a table has no room for the date. Its title should still give it.
export function agoShort(iso: string | null): string {
  if (!iso) return 'Never'
  const seconds = Math.max(0, Math.round((Date.now() - new Date(iso).getTime()) / 1000))
  if (seconds < 60) return `${seconds} s`
  if (seconds < 3600) return `${Math.floor(seconds / 60)} min`
  if (seconds < 86400) return `${Math.floor(seconds / 3600)} h`
  return `${Math.floor(seconds / 86400)} d`
}

export const count = (n: number) => n.toLocaleString('en-US')
