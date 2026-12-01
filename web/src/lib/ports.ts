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

// Routed VLAN interfaces, by name: Juniper's irb.100, Cisco's BD10 and BDI10, and Vlan10 and the like.
// Devices often report these as Ethernet, so their type can't be trusted to say what they are.
const VLAN_INTERFACE = /^(irb(\.\d+)?$|(vlan|vlanif|vl|bd|bdi|bvi)[-_ ]?\d)/i
const SUB_INTERFACE = /\.\d+$|\.SI\.\d+$/i
// Interfaces a Linux host builds in software: container and VM bridges, veth pairs, tunnels and
// bonds. Linux reports most of them as Ethernet, so they'd otherwise be drawn as jacks.
// Ports a Cisco firewall has inside itself: the backplane link to its own software and the taps
// its services listen on. It reports them as Ethernet, but nothing can be plugged into them.
const INTERNAL = /^internal-(data|control)\d|_tap$/i
const LINUX_VIRTUAL = /^(br-[0-9a-f]+|br\d+|docker\d+|veth|virbr|vnet\d|tap|tun\d|cali|flannel|cni\d|kube-|vxlan|wg\d|bond\d|team\d|dummy|lo$)/i

export type PortKind = 'physical' | 'vlan' | 'sub' | 'virtual'

// Types that are never hardware, whatever else the device says about them.
// Type 53 ("proprietary virtual") isn't here: Cisco firewalls report their real ports with it.
const LOGICAL_TYPES = new Set([23, 24, 131, 135, 136, 161, 209])
// Names only hardware carries, such as Ethernet1/2 or TenGigabitEthernet0/0/1. Some firewalls report
// their real ports with a type of "other", and this is what still tells them apart.
const HARDWARE_NAME = /^((fast|gigabit|tengigabit|twentyfivegig|fortygigabit|hundredgig)?e(thernet)?|management|mgmt)\s?\d+(\/\d+)*$/i

type Classified = Pick<Port, 'if_type' | 'name'> & { connector_present?: boolean; layer?: Port['layer'] }

export function portKind(port: Classified): PortKind {
  if (VLAN_INTERFACE.test(port.name)) return 'vlan'
  if (port.if_type === 135 || SUB_INTERFACE.test(port.name)) return 'sub'
  if (LINUX_VIRTUAL.test(port.name) || INTERNAL.test(port.name)) return 'virtual'
  // The server has worked it out from the device's ports as a whole, where one port alone can't say.
  if (port.layer) return port.layer === 'lag' ? 'virtual' : port.layer
  if (PHYSICAL_TYPES.has(port.if_type)) return 'physical'
  if (LOGICAL_TYPES.has(port.if_type)) return 'virtual'
  if (HARDWARE_NAME.test(port.name)) return 'physical'
  // Cisco firewalls report type 53 for everything and say every interface has a connector, named
  // sub-interfaces and port-channels included, so there the connector says nothing.
  return port.if_type !== 53 && port.connector_present ? 'physical' : 'virtual'
}

export const PORT_KIND_LABEL: Record<PortKind, string> = { physical: 'Physical', vlan: 'VLAN interfaces', sub: 'Sub-interfaces', virtual: 'Other virtual' }

export const isPhysical = (port: Classified) => portKind(port) === 'physical'

// What a port is, in words. The name says more than the type for routed VLAN interfaces.
export function portTypeName(port: Classified): string {
  if (/^irb/i.test(port.name) && portKind(port) === 'vlan') return 'IRB (routed VLAN)'
  if (/^bd/i.test(port.name) && portKind(port) === 'vlan') return 'Bridge domain'
  if (port.layer === 'lag') return 'Link aggregate'
  if (portKind(port) === 'vlan') return 'VLAN interface'
  if (portKind(port) === 'sub') return 'Sub-interface'
  // A real port whose device reports an odd type is still an Ethernet port to whoever reads this.
  if (portKind(port) === 'physical' && !PHYSICAL_TYPES.has(port.if_type)) return 'Ethernet'
  return ifTypeName(port.if_type)
}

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
