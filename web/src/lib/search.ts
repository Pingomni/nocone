// What each kind of search result is called, in the order results arrive.
const LABELS: Record<string, string> = {
  device: 'Devices',
  port: 'Ports',
  vlan: 'VLANs on devices',
  address: 'Addresses on devices',
  'seen host': 'Hosts seen on the network',
  neighbour: 'Neighbours',
  'routing peer': 'Routing peers',
  hardware: 'Hardware',
  sensor: 'Sensors',
  service: 'Services',
  subnet: 'Subnets',
  'address plan': 'Address plan',
  client: 'Clients',
  'planned vlan': 'VLANs in the plan',
}

export const searchLabel = (type: string) => LABELS[type] ?? type.charAt(0).toUpperCase() + type.slice(1)

// What a group's results open, said once under its heading where it isn't obvious.
export const SEARCH_NOTE: Record<string, string> = {
  'seen host': 'Addresses in a device’s ARP or forwarding table. Each opens Find a host, which says where it is plugged in.',
  address: 'Addresses configured on a monitored device.',
}
