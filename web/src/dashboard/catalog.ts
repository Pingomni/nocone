import type { LucideIcon } from 'lucide-react'
import { Activity, Bell, BellRing, Boxes, ChartLine, ChartNoAxesColumn, Clock, EthernetPort, Gauge, Grid3x3, Hash, History, LayoutGrid, Network, NotebookPen, Radar, Receipt, ScrollText, Server, Share2, Terminal, Thermometer } from 'lucide-react'

export type FieldType = 'device' | 'port' | 'sensor' | 'select' | 'number' | 'text' | 'textarea' | 'range'

export interface Field {
  key: string
  label: string
  type: FieldType
  options?: [string, string][]
  placeholder?: string
  /** Shown only when another setting has this value. */
  when?: [string, string[]]
  required?: boolean
}

export interface WidgetType {
  title: string
  note: string
  group: 'Overview' | 'Status' | 'Graphs' | 'Rankings' | 'Alerts' | 'Logs' | 'Other'
  icon: LucideIcon
  w: number
  h: number
  fields?: Field[]
  /** It names itself, so the title bar only appears while arranging the page. */
  bare?: boolean
  /** A taller height for when it's stacked on a narrow screen. */
  narrowH?: number
  /** What to keep in mind when reading it. */
  headNote?: string
}

export const STAT_METRICS: [string, string][] = [['devices_up', 'Devices up'], ['devices_down', 'Devices down'], ['ports_up', 'Ports up'], ['ports_down', 'Ports down'], ['alerts', 'Active alerts'], ['critical', 'Critical alerts'], ['in_bps', 'Traffic in'], ['out_bps', 'Traffic out']]
export const DEVICE_GRAPHS: [string, string][] = [['traffic', 'Traffic'], ['cpu', 'Processor use'], ['latency', 'Latency'], ['availability', 'Availability'], ['uptime', 'Uptime'], ['poll', 'Time to poll']]
export const PORT_GRAPHS: [string, string][] = [['traffic', 'Traffic'], ['percent', 'Use'], ['unicast', 'Unicast packets'], ['nonunicast', 'Multicast and broadcast'], ['pktsize', 'Packet size'], ['errors', 'Errors'], ['discards', 'Discards'], ['ipv6', 'IPv6 traffic']]
export const PORT_RANKINGS: [string, string][] = [['use', 'Use of its speed'], ['in', 'Traffic in'], ['out', 'Traffic out'], ['errors', 'Errors'], ['discards', 'Discards']]
export const DEVICE_RANKINGS: [string, string][] = [['cpu', 'Processor use'], ['latency', 'Latency'], ['poll', 'Time to poll'], ['ports_down', 'Ports down']]
const COUNT: Field = { key: 'n', label: 'How many', type: 'number', placeholder: '10' }
const RANGE: Field = { key: 'range', label: 'Time range', type: 'range' }

export const WIDGETS: Record<string, WidgetType> = {
  network_summary: { title: 'Devices and ports', note: 'Devices up and ports up, in one card', group: 'Overview', icon: Server, w: 4, h: 3, bare: true },
  traffic_summary: { title: 'Traffic, uplink and exchange', note: 'All traffic, uplinks and exchanges, in one card', group: 'Overview', icon: ChartLine, w: 5, h: 3, bare: true, narrowH: 8 },
  health_banner: { title: 'Network health', note: 'Whether anything needs attention, in one line', group: 'Overview', icon: Activity, w: 12, h: 2, bare: true, narrowH: 3 },
  devices_tile: { title: 'Devices up', note: 'How many devices are answering', group: 'Overview', icon: Server, w: 3, h: 3, bare: true },
  ports_tile: { title: 'Ports up', note: 'How many ports are up', group: 'Overview', icon: EthernetPort, w: 3, h: 3, bare: true },
  alerts_tile: { title: 'Active alerts count', note: 'How many alerts are firing, by severity', group: 'Overview', icon: Bell, w: 3, h: 3, bare: true },
  traffic_tile: { title: 'Traffic now', note: 'All traffic now, with its recent history', group: 'Overview', icon: ChartLine, w: 3, h: 3, bare: true },
  attention: { title: 'What needs attention', note: 'Problems and alerts, most urgent first. Hidden when there are none', group: 'Overview', icon: BellRing, w: 12, h: 9 },
  recent_changes: { title: 'What changed recently', note: 'The latest events across the network', group: 'Overview', icon: History, w: 4, h: 9 },
  live_network: { title: 'Live network', note: 'Each device with its traffic moving', group: 'Overview', icon: Network, w: 12, h: 9 },
  busiest_ports: { title: 'Busiest ports', note: 'By current use of port speed', group: 'Overview', icon: ChartNoAxesColumn, w: 4, h: 8, headNote: 'By current use of port speed' },
  devices_down: { title: 'Devices down', note: 'Devices that are not responding', group: 'Overview', icon: Server, w: 4, h: 8 },

  status: { title: 'Status summary', note: 'Devices, ports, alerts and traffic at a glance', group: 'Status', icon: LayoutGrid, w: 12, h: 4 },
  stat: { title: 'Single number', note: 'One number, large enough to read across a room', group: 'Status', icon: Hash, w: 3, h: 4, fields: [{ key: 'metric', label: 'Show', type: 'select', options: STAT_METRICS }] },
  devices: { title: 'Device list', note: 'Devices with their status, with problems first', group: 'Status', icon: Server, w: 6, h: 9, fields: [{ key: 'status', label: 'Show', type: 'select', options: [['', 'All devices'], ['problems', 'Only with a problem']] }, COUNT] },
  sensors: { title: 'Sensors', note: 'Readings outside their limits, or all of them', group: 'Status', icon: Thermometer, w: 6, h: 9, fields: [{ key: 'show', label: 'Show', type: 'select', options: [['problems', 'Only warnings and alerts'], ['all', 'All sensors']] }, { key: 'class', label: 'Class', type: 'select', options: [['', 'Every class'], ['temperature', 'Temperature'], ['voltage', 'Voltage'], ['current', 'Current'], ['power', 'Power'], ['fanspeed', 'Fan speed'], ['dbm', 'Optical power']] }, COUNT] },
  checks: { title: 'Service checks', note: 'Websites, ports, DNS and certificates', group: 'Status', icon: Activity, w: 6, h: 8, fields: [{ key: 'show', label: 'Show', type: 'select', options: [['all', 'All checks'], ['failed', 'Only failing']] }] },
  bills: { title: 'Bills', note: 'Traffic bills, closest to their limit first', group: 'Status', icon: Receipt, w: 6, h: 8, fields: [COUNT] },

  role_traffic: { title: 'Uplink or exchange traffic', note: 'Ports described UPLINK: or EX:, added together', group: 'Graphs', icon: ChartLine, w: 6, h: 3, bare: true, fields: [{ key: 'role', label: 'Show', type: 'select', options: [['uplink', 'Uplink traffic'], ['exchange', 'Exchange traffic']] }, RANGE] },
  traffic: { title: 'Network traffic', note: 'All ports added together', group: 'Graphs', icon: ChartLine, w: 8, h: 9, headNote: 'Traffic that crosses two devices counts twice', fields: [RANGE] },
  device_graph: { title: 'Device graph', note: 'Traffic, processor, latency and more, for one device', group: 'Graphs', icon: Server, w: 6, h: 9, fields: [{ key: 'device', label: 'Device', type: 'device', required: true }, { key: 'kind', label: 'Graph', type: 'select', options: DEVICE_GRAPHS }, RANGE] },
  port_graph: { title: 'Port graph', note: 'Any graph of one port', group: 'Graphs', icon: EthernetPort, w: 6, h: 9, fields: [{ key: 'device', label: 'Device', type: 'device', required: true }, { key: 'port', label: 'Port', type: 'port', required: true }, { key: 'kind', label: 'Graph', type: 'select', options: PORT_GRAPHS }, RANGE] },
  reading: { title: 'Sensor reading', note: 'One reading with its status and recent history', group: 'Graphs', icon: Gauge, w: 3, h: 6, fields: [{ key: 'device', label: 'Device', type: 'device', required: true }, { key: 'sensor', label: 'Reading', type: 'sensor', required: true }, RANGE] },
  heatmap: { title: 'Port heatmap', note: "How busy each of a device's ports is", group: 'Graphs', icon: Grid3x3, w: 6, h: 6, fields: [{ key: 'device', label: 'Device', type: 'device', required: true }] },
  map: { title: 'Network map', note: 'Devices and links, colored by load', group: 'Graphs', icon: Share2, w: 8, h: 14 },

  top_ports: { title: 'Top ports', note: 'Ranked by use, traffic, errors or discards', group: 'Rankings', icon: ChartNoAxesColumn, w: 6, h: 9, fields: [{ key: 'metric', label: 'Rank by', type: 'select', options: PORT_RANKINGS }, { key: 'kind', label: 'Ports', type: 'select', options: [['physical', 'Physical only'], ['', 'All ports']] }, COUNT] },
  top_devices: { title: 'Top devices', note: 'Ranked by processor, latency, poll time or ports down', group: 'Rankings', icon: Boxes, w: 6, h: 9, fields: [{ key: 'metric', label: 'Rank by', type: 'select', options: DEVICE_RANKINGS }, COUNT] },
  talkers: { title: 'Top talkers', note: 'From NetFlow and IPFIX', group: 'Rankings', icon: Radar, w: 6, h: 10 },

  alerts: { title: 'Active alerts', note: 'What has failed, worst first', group: 'Alerts', icon: Bell, w: 12, h: 8, fields: [{ key: 'severity', label: 'At least', type: 'select', options: [['', 'Any severity'], ['serious', 'Serious'], ['critical', 'Critical']] }] },
  alert_boxes: { title: 'Alert boxes', note: 'Each failed alert as a box, for a wall screen', group: 'Alerts', icon: BellRing, w: 12, h: 6, fields: [{ key: 'severity', label: 'At least', type: 'select', options: [['', 'Any severity'], ['serious', 'Serious'], ['critical', 'Critical']] }] },
  alert_history: { title: 'Alerts raised', note: 'How many, day by day', group: 'Alerts', icon: ChartNoAxesColumn, w: 4, h: 9, headNote: 'Last 24 hours' },

  events: { title: 'Event log', note: 'What changed', group: 'Logs', icon: History, w: 6, h: 9, fields: [{ key: 'q', label: 'Containing', type: 'text' }, COUNT] },
  syslog: { title: 'Syslog', note: 'What your devices said', group: 'Logs', icon: Terminal, w: 6, h: 9, fields: [{ key: 'q', label: 'Containing', type: 'text' }, COUNT] },
  alert_log: { title: 'Alert log', note: 'Alerts raised and cleared', group: 'Logs', icon: ScrollText, w: 6, h: 9, fields: [{ key: 'q', label: 'Containing', type: 'text' }, COUNT] },

  clock: { title: 'Clock', note: 'For a wall screen', group: 'Other', icon: Clock, w: 3, h: 4, fields: [{ key: 'zone', label: 'Show', type: 'select', options: [['', 'Local time'], ['UTC', 'UTC']] }] },
  note: { title: 'Note', note: 'Text you write, such as who to call', group: 'Other', icon: NotebookPen, w: 4, h: 5, fields: [{ key: 'text', label: 'Text', type: 'textarea' }] },
  links: { title: 'Network neighbours', note: 'Links between devices, busiest first', group: 'Other', icon: Network, w: 6, h: 9, fields: [COUNT] },
}

export interface Placed {
  id: string
  widget: string
  x: number
  y: number
  w: number
  h: number
  config?: Record<string, string>
}

export interface Template {
  key: string
  name: string
  note: string
  layout: Omit<Placed, 'id'>[]
}

// The overview page, for anyone who hasn't arranged their own.
export const OVERVIEW_LAYOUT: Placed[] = [
// "What needs attention" opens with the one-line answer the health banner gave, so the banner isn't in
// it; it's still in Add module for anyone who wants it.
  { id: 'network', widget: 'network_summary', x: 0, y: 0, w: 4, h: 3 },
  { id: 'alerts', widget: 'alerts_tile', x: 4, y: 0, w: 3, h: 3 },
  { id: 'traffic-now', widget: 'traffic_summary', x: 7, y: 0, w: 5, h: 3 },
  { id: 'attention', widget: 'attention', x: 0, y: 3, w: 12, h: 9 },
  { id: 'traffic', widget: 'traffic', x: 0, y: 12, w: 8, h: 9, config: { title: 'Traffic, all ports', style: 'area' } },
  { id: 'changes', widget: 'recent_changes', x: 8, y: 12, w: 4, h: 9 },
  { id: 'live', widget: 'live_network', x: 0, y: 21, w: 12, h: 9 },
  { id: 'raised', widget: 'alert_history', x: 0, y: 30, w: 4, h: 8 },
  { id: 'busiest', widget: 'busiest_ports', x: 4, y: 30, w: 4, h: 8 },
  { id: 'down', widget: 'devices_down', x: 8, y: 30, w: 4, h: 8 },
]

// Starting points for a new dashboard.
export const TEMPLATES: Template[] = [
  { key: 'overview', name: 'Overview', note: 'Status, alerts, traffic and events', layout: [
    { widget: 'status', x: 0, y: 0, w: 12, h: 4 },
    { widget: 'alerts', x: 0, y: 4, w: 12, h: 7 },
    { widget: 'traffic', x: 0, y: 11, w: 8, h: 9 },
    { widget: 'events', x: 8, y: 11, w: 4, h: 9 },
  ] },
  { key: 'wall', name: 'NOC wall screen', note: 'Large, readable from across a room, and nothing to click', layout: [
    { widget: 'stat', x: 0, y: 0, w: 3, h: 4, config: { metric: 'devices_down' } },
    { widget: 'stat', x: 3, y: 0, w: 3, h: 4, config: { metric: 'critical' } },
    { widget: 'stat', x: 6, y: 0, w: 3, h: 4, config: { metric: 'in_bps' } },
    { widget: 'clock', x: 9, y: 0, w: 3, h: 4 },
    { widget: 'alert_boxes', x: 0, y: 4, w: 12, h: 6 },
    { widget: 'map', x: 0, y: 10, w: 8, h: 13 },
    { widget: 'top_ports', x: 8, y: 10, w: 4, h: 13, config: { metric: 'use', kind: 'physical', n: '10' } },
  ] },
  { key: 'capacity', name: 'Capacity', note: 'Busiest ports and devices, and bills near their limit', layout: [
    { widget: 'traffic', x: 0, y: 0, w: 12, h: 9, config: { range: '7d' } },
    { widget: 'top_ports', x: 0, y: 9, w: 6, h: 10, config: { metric: 'use', kind: 'physical', n: '12' } },
    { widget: 'top_devices', x: 6, y: 9, w: 6, h: 10, config: { metric: 'cpu', n: '12' } },
    { widget: 'bills', x: 0, y: 19, w: 12, h: 8 },
  ] },
  { key: 'problems', name: 'Problems', note: 'Everything that needs attention', layout: [
    { widget: 'alerts', x: 0, y: 0, w: 12, h: 8 },
    { widget: 'devices', x: 0, y: 8, w: 6, h: 9, config: { status: 'problems' } },
    { widget: 'sensors', x: 6, y: 8, w: 6, h: 9, config: { show: 'problems' } },
    { widget: 'top_ports', x: 0, y: 17, w: 6, h: 9, config: { metric: 'errors', kind: 'physical', n: '10' } },
    { widget: 'checks', x: 6, y: 17, w: 6, h: 9, config: { show: 'failed' } },
  ] },
  { key: 'blank', name: 'Blank', note: 'Start empty and add what you want', layout: [] },
]
