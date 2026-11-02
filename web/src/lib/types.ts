export interface Device {
  id: string
  host: string
  port: number
  display_name: string
  snmp_version: string
  poll_interval_s: number
  status: 'unknown' | 'up' | 'down'
  status_reason: string
  sys_name: string
  sys_descr: string
  sys_location: string
  sys_contact: string
  uptime_s: number
  cpu_percent: number | null
  last_polled_at: string | null
  last_poll_ms: number
  maintenance_until: string | null
  ports_total: number
  ports_up: number
  ports_down: number
}

export interface Port {
  id: string
  device_id: string
  device_name?: string
  if_index: number
  name: string
  alias: string
  speed_bps: number
  admin_up: boolean
  oper_up: boolean
  in_bps: number
  out_bps: number
  in_errors: number
  out_errors: number
}

export interface DeviceEvent {
  id: number
  device_id: string
  device_name: string
  severity: 'good' | 'warning' | 'serious' | 'critical'
  message: string
  at: string
}

export interface Overview {
  devices_total: number
  devices_up: number
  devices_down: number
  ports_total: number
  ports_up: number
  ports_down: number
  in_bps: number
  out_bps: number
  down: Device[]
  busiest_ports: Port[]
  events: DeviceEvent[]
}

export interface RangeResult {
  times: number[]
  series: { name: string; values: (number | null)[] }[]
}

export interface Account {
  id: string
  username: string
  display_name: string
  role: 'admin' | 'operator' | 'viewer'
  disabled: boolean
  two_factor_enabled: boolean
  must_change_password: boolean
  last_login_at: string | null
}

export interface AuditEntry {
  id: number
  actor_name: string
  action: string
  target: string
  ip: string
  detail: Record<string, unknown>
  at: string
}

export interface Alert {
  id: string
  rule_name: string
  device_id: string
  device_name: string
  state: 'pending' | 'firing' | 'resolved'
  severity: 'warning' | 'serious' | 'critical'
  message: string
  started_at: string
  fired_at: string | null
  resolved_at: string | null
  acked_at: string | null
  acked_by: string
}

export type RuleKind = 'device_down' | 'device_cpu' | 'port_down' | 'port_use'

export interface AlertRule {
  id: string
  name: string
  kind: RuleKind
  threshold: number | null
  for_seconds: number
  severity: Alert['severity']
  enabled: boolean
  open_alerts: number
}

export interface Channel {
  id: string
  name: string
  kind: 'webhook' | 'slack' | 'telegram' | 'email'
  target: string
  min_severity: Alert['severity']
  enabled: boolean
  last_error: string
  last_sent_at: string | null
}

export const deviceName = (d: Device) => d.display_name || d.sys_name || d.host
