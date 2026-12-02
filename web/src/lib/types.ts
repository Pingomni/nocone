export interface ReportSchedule {
  id: string
  report: string
  custom_report_id: string
  custom_name: string
  days: number
  frequency: string
  channel_id: string
  next_run_at: string
  last_run_at: string | null
  last_error: string
}

export interface FlowTalker {
  src: string
  dst: string
  protocol: number
  dst_port: number
  bytes: number
  packets: number
}

export interface Collector {
  id: string
  name: string
  site: string
  last_seen_at: string | null
  created_at: string
  devices: number
}

export interface Device {
  /** Values of the tenant's own device fields, by field id. */
  custom?: Record<string, string>
  collector_site: string
  id: string
  host: string
  port: number
  display_name: string
  snmp_version: string
  poll_interval_s: number
  status: 'unknown' | 'up' | 'snmp_down' | 'down'
  latency_ms: number | null
  ping_loss: number | null
  ping_loss_avg: number | null
  ping_jitter_ms: number | null
  parent_id: string | null
  profile_id: string
  vendor: string
  device_type: string
  status_reason: string
  sys_name: string
  sys_descr: string
  hardware: string
  serial: string
  os: string
  os_version: string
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
  disabled_kinds: string[]
  poll_timings: Record<string, number>
}

export interface DeletedPort {
  id: string
  device_id: string
  if_index: number
  name: string
  alias: string
  if_type: number
  speed_bps: number
  mac: string
  mtu: number
  deleted_at: string
}

export interface Port {
  id: string
  device_id: string
  device_name?: string
  if_index: number
  name: string
  alias: string
  if_type: number
  speed_bps: number
  admin_up: boolean
  oper_up: boolean
  in_bps: number
  out_bps: number
  in_errors: number
  out_errors: number
  mac: string
  mtu: number
  in_pps: number
  out_pps: number
  last_change_at: string | null
  descr: string
  duplex: string
  pvid: number
  trunk: boolean
  in_discards: number
  out_discards: number
  in_unknown: number
  promiscuous: boolean
  connector_present: boolean
  /** Set where the device's interface types can't tell a real port from what's built on it. */
  layer?: 'physical' | 'sub' | 'lag'
  /** The front-panel port a named interface sits on, when it could be worked out. */
  position?: string
  has_ipv6: boolean
  vlans: { id: number; tagged: boolean }[]
  ignored: boolean
}

export interface DeviceEvent {
  id: number
  device_id: string
  device_name: string
  severity: 'good' | 'warning' | 'serious' | 'critical'
  message: string
  at: string
}

export interface RoleTraffic { ports: number; down: number; in_bps: number; out_bps: number }

export interface Overview {
  /** Only for platform administrators, when graphs are close to stopping. */
  disk_low?: { free_bytes: number; limit_bytes: number } | null
  devices: LiveDevice[]
  devices_total: number
  devices_up: number
  devices_down: number
  devices_unreachable: number
  customer_links_down: number
  uplink: RoleTraffic
  exchange: RoleTraffic
  ports_total: number
  ports_up: number
  ports_down: number
  in_bps: number
  out_bps: number
  down: Device[]
  busiest_ports: Port[]
  events: DeviceEvent[]
}

export interface IpamSection { id: string; name: string; description: string; subnets: number }
export interface IpamClient { id: string; name: string; contact: string; email: string; phone: string; notes: string; source: string; custom: Record<string, string> | null; subnets: number; addresses: number; vlans: number }
export interface IpamService { id: string; name: string; description: string; custom: Record<string, string> | null; subnets: number; addresses: number; vlans: number }
export interface IpamField { id: string; applies_to: string; name: string; kind: string; choices: string[]; required: boolean; position: number }
export interface IpamVRF { id: string; name: string; rd: string; description: string; source: string; subnets: number; client_id: string | null; client_name: string; custom: Record<string, string> | null }
export interface IpamVLAN { id: string; number: number; name: string; description: string; source: string; subnets: number; devices: number; client_id: string | null; client_name: string; service_id: string | null; service_name: string; custom: Record<string, string> | null }
export interface IpamSubnet {
  id: string
  section_id: string
  section_name: string
  vrf_id: string | null
  vrf_name: string
  vlan_id: string | null
  vlan_number: number | null
  vlan_name: string
  client_id: string | null
  client_name: string
  service_id: string | null
  service_name: string
  custom: Record<string, string> | null
  cidr: string
  description: string
  location: string
  threshold: number
  scan: boolean
  source: string
  parent_id: string | null
  used: number
  reserved: number
  taken: string
  free_count: string
  capacity: string
  percent: number
  scanning: boolean
  last_scan_at: string | null
  last_scan_alive: number | null
}
export interface IpamAddress {
  id: string
  subnet_id: string
  subnet_cidr: string
  address: string
  state: string
  hostname: string
  description: string
  owner: string
  mac: string
  device_id: string | null
  device_name: string
  port: string
  seen_on: string
  source: string
  last_seen: string | null
  client_id: string | null
  client_name: string
  service_id: string | null
  service_name: string
  vlan_id: string | null
  vlan_number: number | null
  vlan_name: string
  vrf_id: string | null
  vrf_name: string
  custom: Record<string, string> | null
  dns_name: string
  dns_status: '' | 'match' | 'mismatch' | 'no_forward' | 'none'
  dns_checked_at: string | null
}
export interface IpamSubnetDetail extends IpamSubnet {
  addresses: IpamAddress[]
  children: IpamSubnet[]
  free: { first: string; last: string; count: string }[]
  next_free: string
  truncated: boolean
}
export interface IpamSpace { levels: { prefix: number; count: string }[]; blocks: string[]; level: number; list: string[] }
export interface IpamLinkedPort { id: string; device_id: string; device_name: string; name: string; alias: string; admin_up: boolean; oper_up: boolean; in_bps: number; out_bps: number }
export interface IpamLinked { subnets: IpamSubnet[]; addresses: IpamAddress[]; vlans: IpamVLAN[]; ports: IpamLinkedPort[] }
export interface IpamLookup {
  query: string
  kind: 'address' | 'name'
  server: string
  took_ms: number
  status: '' | 'match' | 'mismatch' | 'no_forward' | 'none'
  names: { name: string; addresses: string[]; matches: boolean }[]
  a: string[]
  aaaa: string[]
  cname: string
  mx: { host: string; preference: number }[]
  ns: string[]
  txt: string[]
  error: string
}
export interface IpamChange { at: string; actor: string; action: string; target: string }
export interface IpamImportResult { added: number; skipped: number; errors: string[] }

export interface TraceTarget {
  id: string
  /** The last of your devices on the path: where it leaves your network. */
  exit_device_id?: string
  exit_device?: string
  name: string
  host: string
  method: string
  port: number
  interval_s: number
  max_hops: number
  loss_warn: number
  latency_warn: number
  enabled: boolean
  last_run_at: string | null
  last_error: string
  address: string
  reached: boolean
  samples: number
  final_ms: number | null
  final_avg_ms: number | null
  final_loss: number
  state: 'waiting' | 'ok' | 'latency' | 'loss' | 'unreachable' | 'loop' | 'error'
  diagnosis: string
  hops: number
}
export interface TraceHop { hop: number; ip: string; name: string; sent: number; lost: number; loss: number; last_ms: number | null; avg_ms: number | null; min_ms: number | null; max_ms: number | null; final: boolean }
export interface TraceDiagnosis { state: string; summary: string; hop: number; ignored: number[] }
export interface TraceDetail { target: TraceTarget; hops: TraceHop[]; changes: { at: string; was: string[]; now: string[] }[]; diagnosis: TraceDiagnosis; notice: string }
export interface TraceList { targets: TraceTarget[]; times: number[]; latency: Record<string, (number | null)[]> }
export interface TraceOnce { hops: TraceHop[]; diagnosis: TraceDiagnosis; address: string }

export interface ListenerState { listening: boolean; port: number; error: string; fixed: boolean }
export interface ListenerValues { udp_enabled: boolean; udp_port: number; tcp_enabled: boolean; tcp_port: number; tls_enabled: boolean; tls_port: number; trap_enabled: boolean; trap_port: number; flow_enabled: boolean; flow_port: number; listen_address: string }
export interface ServiceView {
  enabled: boolean
  has_secret: boolean
  status: { state: 'off' | 'on' | 'error' | 'fixed'; error: string }
  url?: string
  start_tls?: boolean
  ca_pem?: string
  bind_dn?: string
  base_dn?: string
  user_filter?: string
  admin_group?: string
  operator_group?: string
  root_url?: string
  metadata_url?: string
  metadata_xml?: string
  cert_pem?: string
  issuer?: string
  client_id?: string
  redirect_url?: string
  tenant?: string
  role?: string
  label?: string
}
export interface SystemConfig {
  listeners: ListenerValues
  receives_here: boolean
  status?: { udp: ListenerState; tcp: ListenerState; tls: ListenerState; traps: ListenerState; flows: ListenerState; traps_refused?: { address: string; reason: string; traps: number; last_seen: string }[] }
  services: Record<string, ServiceView>
  saml?: SamlInfo
}

export interface SamlInfo {
  entity_id: string
  sign_in_url: string
  cert_expires?: string
  read_at: string
  from_address: boolean
  refresh_error?: string
  last_success?: { at: string; user?: string }
  last_failure?: { at: string; reason?: string; detail?: string }
}

export interface Problem {
  id: string
  device_id: string | null
  device_name: string
  kind: string
  severity: 'warning' | 'serious' | 'critical'
  state: 'open' | 'resolved'
  title: string
  cause: string
  advice: string
  evidence: string[]
  occurrences: number
  opened_at: string | null
  last_seen: string
  resolved_at: string | null
  acked_by: string
  acked_at: string | null
  closed_by: string
  closed_at: string | null
}

export interface ProblemScan {
  devices: number
  opened: number
  open: number
  watching: number
  resolved: number
}

export interface LiveDevice {
  id: string
  name: string
  host: string
  status: string
  in_bps: number
  out_bps: number
  ports_up: number
  ports_total: number
  cpu_percent: number | null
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
  scoped: boolean
  groups: string[]
  access: AccessEntry[]
  custom_role_id: string
}

/** A group or device a user limited to some devices may reach, and whether only to look. */
export interface AccessEntry {
  kind: 'group' | 'device'
  id: string
  view_only: boolean
}

export interface CustomRole {
  id: string
  name: string
  permissions: string[]
  users: number
}

export interface TenantInfo {
  id: string
  name: string
  users: number
  devices: number
  created_at: string
  suspended_at: string | null
  internal_targets: boolean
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
  details: { metric: string; op: string; value: string; actual: string }[]
  ignored_until: string | null
  ignored_until_ok: boolean
  entity_type: string
  entity_key: string
  entity_name: string
  rule_id: string
  rule_kind: string
  checked_at: string | null
  last_alerted: string | null
}

export type RuleKind = 'device_down' | 'snmp_down' | 'device_cpu' | 'port_down' | 'port_use' | 'entity_state' | 'syslog_match' | 'trap_match' | 'check_failed' | 'collector_offline' | 'port_anomaly' | 'checker' | 'service_down' | 'service_restart' | 'loop_detected' | 'ddos' | 'config_rule'

export interface AlertRule {
  id: string
  name: string
  kind: RuleKind
  threshold: number | null
  for_seconds: number
  severity: Alert['severity']
  enabled: boolean
  open_alerts: number
  escalate_after_s: number
  escalation_policy_id?: string
  pattern: string
  entity_type: string
  conditions: CheckerCondition[]
  match_all: boolean
  ruleset: CheckerRuleset
  message: string
  send_recovery: boolean
  channel_ids: string[]
  /** Part of a template: it then covers only the template's devices. */
  template_id?: string
  template_name?: string
}

export interface CheckerCondition {
  metric: string
  op: string
  value: string
}

export interface CheckerRuleset {
  condition?: 'AND' | 'OR'
  rules?: CheckerRuleset[]
  scope?: 'device' | 'entity'
  metric?: string
  op?: string
  value?: string
}

export interface CheckerMetric {
  key: string
  label: string
  unit?: string
  text?: boolean
  also?: string
  /** It can be read over a period: its average, lowest, highest, change, or whether anything arrived. */
  history?: boolean
}

export interface CheckerCatalog {
  entity_types: { key: string; label: string; metrics: CheckerMetric[] }[]
  device_fields: CheckerMetric[]
}

export interface CheckerEntry {
  key: string
  device_id: string
  device: string
  entity: string
  status: 'ok' | 'failing' | 'pending' | 'firing' | 'ignored'
  alert_id?: string
  since?: string
  values: Record<string, string>
}

export interface CheckerTest {
  matched: number
  failing: number
  entries: CheckerEntry[]
}

export interface Channel {
  id: string
  name: string
  kind: 'webhook' | 'slack' | 'telegram' | 'email' | 'ntfy' | 'pagerduty' | 'push'
  target: string
  min_severity: Alert['severity']
  enabled: boolean
  escalation_only: boolean
  last_error: string
  last_sent_at: string | null
  /** When it's on call; null means always. */
  duty: Duty | null
  on_duty_now: boolean
  /** The message template; null when it's kept in older settings or there is none. */
  template: string | null
}

/** On-call times: windows on days 1 (Monday) to 7 (Sunday), read in tz. */
export interface Duty {
  tz: string
  windows: { days: number[]; from: string; to: string }[]
}

export interface Entity {
  id: string
  device_id: string
  kind: string
  name: string
  value: number | null
  unit: string
  state: '' | 'ok' | 'warning' | 'critical'
  state_text: string
  attrs: Record<string, string>
  limit_low: number | null
  limit_high: number | null
  limit_warn_low: number | null
  limit_warn_high: number | null
  limits_auto: boolean
  ignored: boolean
  class: string
  limits: { low: number | null; warn_low: number | null; warn_high: number | null; high: number | null }
  event: string
  event_changed_at: string | null
}

export interface SearchResult {
  type: string
  title: string
  detail: string
  device_id: string
  link: string
}

export interface Topology {
  nodes: { id: string; label: string; status: string; external: boolean; count?: number }[]
  links: { source: string; target: string; source_port: string; target_port: string; use_percent: number; bps: number; found?: 'neighbour' | 'link' | 'network'; via?: string }[]
}

export interface DiscoveryJob {
  id: string
  target: string
  status: 'running' | 'done' | 'failed'
  total: number
  scanned: number
  found: number
  added: number
  error: string
  started_at: string
  scheduled: boolean
}

export interface DiscoverySchedule {
  id: string
  target: string
  port: number
  poll_interval_s: number
  every_minutes: number
  enabled: boolean
  created_by: string
  created_at: string
  last_run_at: string | null
  last_status: '' | 'running' | 'done' | 'failed'
  last_found: number
  last_added: number
  added_total: number
  next_run_at: string | null
}

export interface ProfileInfo {
  id: string
  name: string
  vendor: string
  type: string
  items: number
  provenance: string[]
}

export interface APIToken {
  id: string
  name: string
  read_only: boolean
  limited: boolean
  permissions: string[]
  networks: string[]
  expires_at: string | null
  last_used_at: string | null
  last_used_ip: string
}

export interface GroupRule { field: string; op: string; value: string }

export interface DeviceGroup {
  id: string
  name: string
  devices: string[]
  /** Empty when the devices are chosen by hand. */
  rules: GroupRule[]
  match_any: boolean
}

export interface FleetEntity extends Entity {
  device_name: string
}

export interface LogEntry {
  id: number
  device_id: string
  device_name: string
  severity: number
  app: string
  message: string
  at: string
}

export interface TrapEntry {
  id: number
  device_id: string
  device_name: string
  trap_oid: string
  trap_name: string
  vars: Record<string, string>
  at: string
}

export interface ServiceCheck {
  id: string
  name: string
  kind: 'http' | 'tcp' | 'dns' | 'tls' | 'ping'
  target: string
  interval_s: number
  expect: string
  status: 'unknown' | 'ok' | 'failed'
  detail: string
  latency_ms: number | null
  cert_expires: string | null
  last_run_at: string | null
  /** False for a check that's paused. */
  enabled: boolean
  fail_after: number
  timeout_s: number
  contains: string
  insecure: boolean
  cert_days: number
  /** Runs in a row that have failed. */
  fails: number
  status_since: string | null
  uptime_24h: number | null
  follow_redirects: boolean
  /** A website slower than this fails. 0 sets no limit. */
  slow_ms: number
  not_contains: string
  cert_warn_days: number
  /** What the last run found, for a website or certificate check. */
  info: WebCheckInfo
  cert_changed_at: string | null
}

export interface WebCheckInfo {
  status?: number
  final_url?: string
  redirects?: number
  address?: string
  protocol?: string
  server?: string
  lookup_ms?: number
  connect_ms?: number
  tls_ms?: number
  wait_ms?: number
  cert?: {
    subject: string; names: string[]; issuer: string; not_before: string; not_after: string; serial: string; fingerprint: string
    key: string; signature: string; trusted: boolean; name_matches: boolean; self_signed: boolean
    chain: { subject: string; issuer: string; not_after: string }[]; chain_ends?: string; tls: string; cipher: string; problems: string[]
  }
}

export const deviceName = (d: Device) => d.display_name || d.sys_name || d.host

export interface Bill {
  id: string
  name: string
  kind: 'cdr' | 'quota'
  basis: 'max' | 'sum'
  commit_bps: number
  quota_bytes: number
  billing_day: number
  customer_id: string
  reference: string
  notes: string
  created_at: string
  last_sample_at: string | null
  port_ids: string[]
  ports?: { id: string; device_id: string; device_name: string; name: string; alias: string; removed: boolean }[]
  period_start: string
  period_end: string
  usage: { in_95_bps: number; out_95_bps: number; rate_95_bps: number; in_bytes: number; out_bytes: number; samples: number }
  used_percent: number
  over_bps: number
  over_bytes: number
  expected_samples: number
  expected_so_far: number
}

export interface BillPeriod {
  id: string
  kind: 'cdr' | 'quota'
  basis: 'max' | 'sum'
  commit_bps: number
  quota_bytes: number
  in_95_bps: number
  out_95_bps: number
  rate_95_bps: number
  in_bytes: number
  out_bytes: number
  samples: number
  period_start: string
  period_end: string
  over_bps: number
  over_bytes: number
  expected_samples: number
}

/** One of a tenant's own device fields. */
export interface DeviceField {
  id: string
  name: string
  kind: 'text' | 'number' | 'date' | 'choice' | 'link'
  choices: string[]
  show_in_list: boolean
  position: number
  used: number
}
