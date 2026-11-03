import type { Port } from './types'

// Interface types that are real hardware, from the IANA ifType list: Ethernet and its variants,
// SONET, Fibre Channel, wireless radios and GPON. VLANs, PPP sessions, bridges, loopbacks, tunnels
// and link aggregates are all built on top of these.
const PHYSICAL_TYPES = new Set([6, 7, 26, 39, 56, 62, 69, 71, 117, 250])

// Plain names for the interface types seen most, from the IANA ifType list.
const IF_TYPE_NAMES: Record<number, string> = {
  1: 'Other', 6: 'Ethernet', 7: 'Ethernet', 23: 'PPP', 24: 'Loopback', 26: 'Ethernet', 39: 'SONET', 53: 'Virtual', 56: 'Fibre Channel', 62: 'Fast Ethernet', 69: 'Fast Ethernet',
  71: 'Wi-Fi', 94: 'ADSL', 117: 'Gigabit Ethernet', 131: 'Tunnel', 135: 'VLAN', 136: 'VLAN', 161: 'Link aggregate', 209: 'Bridge', 250: 'GPON',
}

export const ifTypeName = (type: number) => IF_TYPE_NAMES[type] ?? (type ? `Type ${type}` : 'Unknown')

export const isPhysical = (port: Pick<Port, 'if_type'>) => PHYSICAL_TYPES.has(port.if_type)

export function portPath(deviceId: string, portId: string, tab?: string) {
  return `/devices/${deviceId}/ports/${portId}${tab ? `?tab=${tab}` : ''}`
}

export type PortState = 'up' | 'down' | 'off'

export const portState = (p: Port): PortState => (!p.admin_up ? 'off' : p.oper_up ? 'up' : 'down')
export const PORT_STATE_LABEL: Record<PortState, string> = { up: 'Up', down: 'Down', off: 'Disabled' }

export function packetRate(value: number) {
  if (value >= 1e6) return `${(value / 1e6).toFixed(1)} Mpps`
  if (value >= 1e3) return `${(value / 1e3).toFixed(value >= 1e5 ? 0 : 1)} kpps`
  return `${value.toFixed(value >= 10 || value === 0 ? 0 : 1)} pps`
}

export function dataSize(bytes: number) {
  const units = ['B', 'KB', 'MB', 'GB', 'TB', 'PB']
  let value = bytes
  let unit = 0
  while (value >= 1000 && unit < units.length - 1) {
    value /= 1000
    unit++
  }
  return `${value.toFixed(unit === 0 || value >= 100 ? 0 : 1)} ${units[unit]}`
}

// Alerts and events name the port in their text, so that's how they're matched to it. The name has
// to end where a word would, or ether1 would also collect ether10's.
export function mentionsPort(text: string, name: string) {
  if (!name) return false
  const escaped = name.replace(/[.*+?^${}()|[\]\\]/g, '\\$&')
  return new RegExp(`\\bport ${escaped}(?=$|[\\s(:,.])`, 'i').test(text)
}
