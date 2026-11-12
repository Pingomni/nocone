import { PolicySelect } from '../components/Escalation'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Activity, BatteryCharging, CircleCheck, Copy, Cpu, Database, Gauge, GitBranch, HardDrive, Layers, Link2, ListChecks, MemoryStick, Plus, Printer, Radio, RadioTower, Route, Server, Shuffle, ShieldCheck, Thermometer, Timer, Trash2, Waypoints, Zap, type LucideIcon, EthernetPort, Network } from 'lucide-react'
import { useEffect, useMemo, useRef, useState } from 'react'
import { Link, useNavigate, useParams, useSearchParams } from 'react-router-dom'
import { Confirm, Status, usePageTitle } from '../components/ui'
import { api } from '../lib/api'
import { agoShort, count } from '../lib/format'
import type { Device, AlertRule, Channel, CheckerCatalog, CheckerCondition, CheckerEntry, CheckerMetric, CheckerRuleset, CheckerTest } from '../lib/types'
import { AlertTabs } from './Alerts'
import { Drawer } from '../components/Drawer'

// What each comparison is called in rule rows.
const OPS: { key: string; label: string; noValue?: boolean }[] = [
  { key: 'eq', label: 'equals' }, { key: 'ne', label: "doesn't equal" },
  { key: 'match', label: 'matches' }, { key: 'notmatch', label: "doesn't match" },
  { key: 'regex', label: 'matches regexp' }, { key: 'notregex', label: "doesn't match regexp" },
  { key: 'in', label: 'in list' }, { key: 'notin', label: 'not in list' },
  { key: 'gt', label: 'above' }, { key: 'ge', label: 'at least' }, { key: 'lt', label: 'below' }, { key: 'le', label: 'at most' },
  { key: 'between', label: 'between' }, { key: 'notbetween', label: 'not between' },
  { key: 'null', label: 'is empty', noValue: true }, { key: 'notnull', label: "isn't empty", noValue: true },
]
const OP_WORD: Record<string, string> = { gt: '>', ge: '≥', lt: '<', le: '≤', eq: 'is', ne: "isn't", match: 'matches', notmatch: "doesn't match", regex: 'matches', notregex: "doesn't match", in: 'in', notin: 'not in', between: 'between', notbetween: 'not between', null: 'is empty', notnull: "isn't empty" }

const ICONS: Record<string, LucideIcon> = {
  device: Server, port: EthernetPort, sensor: Thermometer, status: CircleCheck, processor: Cpu, memory: MemoryStick, storage: HardDrive, power: Zap,
  bgp_peer: Link2, ospf_neighbour: Route, eigrp_peer: GitBranch, sla: Timer, bfd: Activity, vpn_tunnel: ShieldCheck, pseudowire: Shuffle, wireless_ap: RadioTower,
  service: Layers, process: Database, printer_supply: Printer, qos_class: Gauge, item: Waypoints, syslog_match: Radio, trap_match: Radio, check_failed: BatteryCharging, collector_offline: Network,
}
export const entityIcon = (type: string): LucideIcon => ICONS[type] ?? Waypoints

interface Example {
  label: string
  name: string
  type: string
  severity?: AlertRule['severity']
  wait?: number
  any?: boolean
  conditions: string
  rules?: CheckerRuleset[]
}

// Filled-in starting points, to change and test before saving.
const EXAMPLES: Example[] = [
  { label: 'Device is down', name: 'Device down', type: 'device', severity: 'critical', wait: 60, conditions: 'up eq 0' },
  { label: 'Device restarted', name: 'Device restarted', type: 'device', wait: 0, conditions: 'rebooted eq 1' },
  { label: 'Slow to answer', name: 'High latency', type: 'device', wait: 300, conditions: 'latency_ms gt 100' },
  { label: 'Traffic above 85%', name: 'Traffic exceeds 85%', type: 'port', wait: 600, any: true, conditions: 'in_use_percent ge 85\nout_use_percent ge 85', rules: [{ scope: 'entity', metric: 'physical', op: 'eq', value: 'yes' }] },
  { label: 'Port has errors', name: 'Port has errors', type: 'port', wait: 300, any: true, conditions: 'in_errors_rate gt 1\nout_errors_rate gt 1', rules: [{ scope: 'entity', metric: 'physical', op: 'eq', value: 'yes' }] },
  { label: 'Enabled but down', name: 'Port enabled but down', type: 'port', severity: 'serious', wait: 120, conditions: 'admin_status eq up\noper_status ne up', rules: [{ scope: 'entity', metric: 'physical', op: 'eq', value: 'yes' }] },
  { label: 'Port speed changed', name: 'Port speed changed', type: 'port', wait: 0, conditions: 'speed_bps ne @previous' },
  { label: 'Half duplex', name: 'Half duplex port', type: 'port', wait: 300, conditions: 'duplex eq half' },
  { label: 'Temperature out of limits', name: 'Temperature out of limits', type: 'sensor', severity: 'serious', wait: 300, any: true, conditions: 'value gt @limit_high\nvalue lt @limit_low', rules: [{ scope: 'entity', metric: 'class', op: 'eq', value: 'temperature' }] },
  { label: 'Fan out of limits', name: 'Fan speed out of limits', type: 'sensor', severity: 'serious', wait: 300, any: true, conditions: 'value gt @limit_high\nvalue lt @limit_low', rules: [{ scope: 'entity', metric: 'class', op: 'eq', value: 'fanspeed' }] },
  { label: 'Any sensor in alert', name: 'Sensor alert', type: 'sensor', severity: 'serious', wait: 120, conditions: 'event eq alert' },
  { label: 'Status is in alert', name: 'Status alert', type: 'status', severity: 'critical', wait: 60, conditions: 'event eq alert' },
  { label: 'Status is warning', name: 'Status warning', type: 'status', wait: 60, conditions: 'event eq warning' },
  { label: 'Processor above 80%', name: 'Processor above 80%', type: 'processor', wait: 300, conditions: 'value gt 80' },
  { label: 'Memory above 90%', name: 'Memory above 90%', type: 'memory', wait: 300, conditions: 'value gt 90' },
  { label: 'Storage above 85%', name: 'Storage above 85%', type: 'storage', wait: 600, conditions: 'value ge 85' },
  { label: 'BGP session down', name: 'BGP session down', type: 'bgp_peer', severity: 'critical', wait: 120, conditions: 'state_text ne established' },
]

const emptyRuleset = (): CheckerRuleset => ({ condition: 'AND', rules: [] })

// One per line, as "metric comparison value". Returns the first line it can't read.
export function parseConditions(text: string): { conditions: CheckerCondition[]; bad?: string } {
  const conditions: CheckerCondition[] = []
  for (const raw of text.split('\n')) {
    const line = raw.trim()
    if (!line) continue
    const found = line.match(/^(\S+)\s+(\S+)(?:\s+(.*))?$/)
    if (!found) return { conditions, bad: line }
    conditions.push({ metric: found[1], op: found[2], value: (found[3] ?? '').trim() })
  }
  return { conditions }
}

const conditionsText = (conditions: CheckerCondition[]) => conditions.map(c => `${c.metric} ${c.op}${c.value ? ` ${c.value}` : ''}`).join('\n')

function MetricTable({ metrics, onPick }: { metrics: CheckerMetric[]; onPick: (metric: CheckerMetric) => void }) {
  return (
    <div className="tbl metric-table">
      <table>
        <thead><tr><th>Metric</th><th>Description</th><th>Value</th><th>Also accepted</th></tr></thead>
        <tbody>
          {metrics.map(m => (
            <tr key={m.key}>
              <td><button type="button" className="metric-chip" title="Add to the conditions" onClick={() => onPick(m)}>{m.key}</button></td>
              <td>{m.label}{m.unit ? ` (${m.unit})` : ''}</td>
              <td className="dim">{m.text ? '<text>' : '<number>'}</td>
              <td>{m.also && <code className="dim">{m.also}</code>}</td>
            </tr>
          ))}
          <tr><td /><td>Any metric, compared with its value at the last poll</td><td><code className="metric-chip plain">@previous</code></td><td /></tr>
        </tbody>
      </table>
    </div>
  )
}

const deviceName = (d: Device) => d.display_name || d.sys_name || d.host

// Picks devices from the list rather than typing their names. What is chosen becomes an
// "in list" rule, which is what typing the names with commas would have made.
function DevicePicker({ value, onChoose }: { value: string; onChoose: (names: string[]) => void }) {
  const ref = useRef<HTMLDialogElement>(null)
  const [open, setOpen] = useState(false)
  const [search, setSearch] = useState('')
  const [chosen, setChosen] = useState<Set<string>>(new Set())
  const devices = useQuery({ queryKey: ['devices'], queryFn: () => api.get<Device[]>('/devices'), enabled: open })
  useEffect(() => {
    if (!open) return
    setChosen(new Set(value.split(',').map(v => v.trim().toLowerCase()).filter(Boolean)))
    setSearch('')
    ref.current?.showModal()
  }, [open, value])
  const all = useMemo(() => [...(devices.data ?? [])].sort((a, b) => deviceName(a).localeCompare(deviceName(b))), [devices.data])
  const needle = search.trim().toLowerCase()
  const shown = all.filter(d => !needle || `${deviceName(d)} ${d.host} ${d.sys_location ?? ''} ${d.vendor ?? ''}`.toLowerCase().includes(needle))
  const toggle = (name: string, on: boolean) => setChosen(prev => {
    const next = new Set(prev)
    if (on) next.add(name.toLowerCase())
    else next.delete(name.toLowerCase())
    return next
  })
  const picked = all.filter(d => chosen.has(deviceName(d).toLowerCase()))
  const close = () => { ref.current?.close(); setOpen(false) }
  return (
    <>
      <button type="button" className="btn small" onClick={() => setOpen(true)}><ListChecks size={14} aria-hidden="true" /> Choose devices</button>
      {open && (
        <dialog ref={ref} className="device-picker" onCancel={close} onClose={() => setOpen(false)} aria-label="Choose devices">
          <div className="device-picker-head">
            <h2>Choose devices</h2>
            <input className="input" type="search" autoFocus placeholder="Search by name, address, location or vendor" value={search} onChange={e => setSearch(e.target.value)} />
            <div className="device-picker-tools">
              <span className="dim">{picked.length} chosen of {all.length}</span>
              <button type="button" className="link" disabled={shown.length === 0} onClick={() => setChosen(prev => new Set([...prev, ...shown.filter(d => !deviceName(d).includes(',')).map(d => deviceName(d).toLowerCase())]))}>Tick all shown</button>
              <button type="button" className="link" disabled={chosen.size === 0} onClick={() => setChosen(new Set())}>Clear</button>
            </div>
          </div>
          <div className="device-picker-list">
            {devices.isPending && <p className="dim" role="status">Loading devices…</p>}
            {devices.isError && <p className="flash" role="alert">Couldn't load the devices.</p>}
            {devices.data && shown.length === 0 && <p className="dim">No device matches "{search}".</p>}
            {shown.map(d => {
              const name = deviceName(d)
              // Names are kept as a comma-separated list, so one with a comma can't be in it.
              const unusable = name.includes(',')
              return (
                <label key={d.id} className="device-pick" title={unusable ? "A name with a comma can't be chosen here. Use a \"matches\" rule for it." : undefined}>
                  <input type="checkbox" disabled={unusable} checked={chosen.has(name.toLowerCase())} onChange={e => toggle(name, e.target.checked)} />
                  <span className="device-pick-name">{name}</span>
                  <span className="dim mono">{d.host}</span>
                  <span className="dim">{d.sys_location || d.vendor || ''}</span>
                </label>
              )
            })}
          </div>
          <div className="device-picker-foot">
            <button type="button" className="btn primary" disabled={picked.length === 0} onClick={() => { onChoose(picked.map(deviceName)); close() }}>{picked.length === 1 ? 'Use 1 device' : `Use ${picked.length} devices`}</button>
            <button type="button" className="btn" onClick={close}>Cancel</button>
          </div>
        </dialog>
      )}
    </>
  )
}

function RulesetEditor({ node, onChange, onRemove, entityLabel, entityMetrics, deviceFields, allowAttrs, depth }: {
  node: CheckerRuleset
  onChange: (next: CheckerRuleset) => void
  onRemove?: () => void
  entityLabel: string
  entityMetrics: CheckerMetric[]
  deviceFields: CheckerMetric[]
  allowAttrs: boolean
  depth: number
}) {
  const rules = node.rules ?? []
  const setRule = (i: number, next: CheckerRuleset) => onChange({ ...node, rules: rules.map((r, k) => (k === i ? next : r)) })
  const removeRule = (i: number) => onChange({ ...node, rules: rules.filter((_, k) => k !== i) })
  const firstField = deviceFields[0]?.key ?? 'name'
  const withoutClock = entityMetrics.filter(m => m.key !== 'time' && m.key !== 'weekday')
  return (
    <div className={`ruleset${depth ? ' nested' : ''}`}>
      <div className="ruleset-head">
        <div className="segmented" role="group" aria-label="How these rules combine">
          <button type="button" aria-pressed={node.condition !== 'OR'} onClick={() => onChange({ ...node, condition: 'AND' })}>AND</button>
          <button type="button" aria-pressed={node.condition === 'OR'} onClick={() => onChange({ ...node, condition: 'OR' })}>OR</button>
        </div>
        <div className="ruleset-actions">
          <button type="button" className="btn small" onClick={() => onChange({ ...node, rules: [...rules, { scope: 'device', metric: firstField, op: 'match', value: '' }] })}><Plus size={14} aria-hidden="true" /> Add rule</button>
          {depth < 4 && <button type="button" className="btn small" onClick={() => onChange({ ...node, rules: [...rules, emptyRuleset()] })}><Plus size={14} aria-hidden="true" /> Add group</button>}
          {onRemove && <button type="button" className="btn small danger" onClick={onRemove}>Delete group</button>}
        </div>
      </div>
      {rules.map((rule, i) => {
        if (!rule.metric) {
          return <RulesetEditor key={i} node={rule} depth={depth + 1} entityLabel={entityLabel} entityMetrics={entityMetrics} deviceFields={deviceFields} allowAttrs={allowAttrs} onChange={next => setRule(i, next)} onRemove={() => removeRule(i)} />
        }
        const noValue = OPS.find(o => o.key === rule.op)?.noValue
        const isOther = rule.scope === 'entity' && !withoutClock.some(m => m.key === rule.metric)
        return (
          <div className="ruleset-rule" key={i}>
            <select className="input" aria-label="What to test" value={isOther ? 'entity:attr' : `${rule.scope}:${rule.metric}`} onChange={e => {
              const [scope, metric] = e.target.value.split(':')
              setRule(i, { ...rule, scope: scope as 'device' | 'entity', metric: metric === 'attr' ? 'attr.' : metric })
            }}>
              <optgroup label="Device">{deviceFields.map(m => <option key={m.key} value={`device:${m.key}`}>{m.label}</option>)}</optgroup>
              {entityLabel !== 'Device' && (
                <optgroup label={entityLabel}>
                  {withoutClock.map(m => <option key={m.key} value={`entity:${m.key}`}>{m.label.split(':')[0]}</option>)}
                  {allowAttrs && <option value="entity:attr">Another detail…</option>}
                </optgroup>
              )}
            </select>
            {isOther && <input className="input" aria-label="Detail name" spellCheck={false} placeholder="Detail, such as port" value={(rule.metric ?? '').replace(/^attr\./, '')} onChange={e => setRule(i, { ...rule, metric: `attr.${e.target.value}` })} />}
            <select className="input" aria-label="How to compare" value={rule.op} onChange={e => setRule(i, { ...rule, op: e.target.value })}>
              {OPS.map(o => <option key={o.key} value={o.key}>{o.label}</option>)}
            </select>
            {!noValue && <input className="input" aria-label="Rule value" spellCheck={false} value={rule.value ?? ''} onChange={e => setRule(i, { ...rule, value: e.target.value })} />}
            {rule.scope === 'device' && rule.metric === 'name' && <DevicePicker value={rule.op === 'in' || rule.op === 'notin' || rule.op === 'eq' || rule.op === 'ne' ? rule.value ?? '' : ''}
              onChoose={names => setRule(i, { ...rule, op: rule.op === 'notin' || rule.op === 'ne' ? 'notin' : 'in', value: names.join(', ') })} />}
            <button type="button" className="btn small danger" aria-label="Delete this rule" onClick={() => removeRule(i)}><Trash2 size={14} aria-hidden="true" /></button>
          </div>
        )
      })}
    </div>
  )
}

const STATUS: Record<CheckerEntry['status'], { kind: 'good' | 'warning' | 'critical' | 'off' | 'serious'; label: string }> = {
  ok: { kind: 'good', label: 'OK' },
  failing: { kind: 'warning', label: 'Would fail' },
  pending: { kind: 'warning', label: 'Delayed' },
  firing: { kind: 'critical', label: 'Failed' },
  ignored: { kind: 'off', label: 'Suppressed' },
}

function EntryTable({ entries, deviceOnly }: { entries: CheckerEntry[]; deviceOnly: boolean }) {
  return (
    <div className="tbl">
      <table>
        <thead><tr><th>Device</th>{!deviceOnly && <th>Entity</th>}<th>Measured</th><th>Status</th><th className="num">Changed</th></tr></thead>
        <tbody>
          {entries.map(entry => (
            <tr key={entry.key}>
              <td className="nw"><Link to={`/devices/${entry.device_id}`}>{entry.device}</Link></td>
              {!deviceOnly && <td>{entry.entity}</td>}
              <td className="mono checker-values">{Object.entries(entry.values).filter(([, v]) => v !== '').map(([k, v]) => `${k} ${v}`).join(', ') || '–'}</td>
              <td><Status kind={STATUS[entry.status].kind}>{STATUS[entry.status].label}</Status></td>
              <td className="num nw">{entry.since ? agoShort(entry.since) : '–'}</td>
            </tr>
          ))}
        </tbody>
      </table>
    </div>
  )
}

// Step one: choose what to watch, start from an example, or copy a checker.
function EntityPicker({ catalog, rules }: { catalog: CheckerCatalog; rules: AlertRule[] }) {
  const checkers = rules.filter(r => r.kind === 'checker')
  return (
    <div className="checker-pick">
      <section className="panel">
        <h2 className="panel-title">Select alert checker entity type</h2>
        <div className="entity-tiles">
          {catalog.entity_types.map(t => {
            const Icon = entityIcon(t.key)
            return <Link key={t.key} className="entity-tile" to={`/alerts/checkers/new?type=${t.key}`}><Icon size={17} aria-hidden="true" />{t.label}</Link>
          })}
        </div>
      </section>
      <section className="panel">
        <h2 className="panel-title">Start from an example</h2>
        <div className="entity-tiles">
          {EXAMPLES.map(e => {
            const Icon = entityIcon(e.type)
            return <Link key={e.label} className="entity-tile" to={`/alerts/checkers/new?type=${e.type}&example=${encodeURIComponent(e.label)}`}><Icon size={17} aria-hidden="true" />{e.label}</Link>
          })}
        </div>
      </section>
      {checkers.length > 0 && (
        <section className="panel">
          <h2 className="panel-title">Duplicate an existing checker</h2>
          <div className="entity-tiles">
            {checkers.map(r => <Link key={r.id} className="entity-tile" to={`/alerts/checkers/new?type=${r.entity_type}&from=${r.id}`}><Copy size={17} aria-hidden="true" />{r.name}</Link>)}
          </div>
        </section>
      )}
    </div>
  )
}

export function CheckerEditor() {
  const { id } = useParams()
  const [params] = useSearchParams()
  const navigate = useNavigate()
  const queryClient = useQueryClient()
  usePageTitle(id ? 'Edit checker' : 'Add checker')
  const catalog = useQuery({ queryKey: ['checker-catalog'], queryFn: () => api.get<CheckerCatalog>('/alert-rules/catalog'), staleTime: 3_600_000 })
  const channels = useQuery({ queryKey: ['channels'], queryFn: () => api.get<Channel[]>('/channels'), retry: false })
  const rulesQuery = useQuery({ queryKey: ['alert-rules'], queryFn: () => api.get<AlertRule[]>('/alert-rules') })
  const sourceId = id ?? params.get('from') ?? undefined
  const source = rulesQuery.data?.find(r => r.id === sourceId)
  const typeParam = params.get('type')
  const example = EXAMPLES.find(e => e.label === params.get('example'))
  const entityType = source?.entity_type ?? typeParam ?? ''
  const [name, setName] = useState('')
  const [severity, setSeverity] = useState<AlertRule['severity']>('critical')
  const [wait, setWait] = useState('300')
  const [escalate, setEscalate] = useState('0')
  const [policy, setPolicy] = useState('')
  const [message, setMessage] = useState('')
  const [recovery, setRecovery] = useState(true)
  const [matchAll, setMatchAll] = useState(true)
  const [conditionText, setConditionText] = useState('')
  const [ruleset, setRuleset] = useState<CheckerRuleset>(emptyRuleset)
  const [channelIds, setChannelIds] = useState<string[]>([])
  const [enabled, setEnabled] = useState(true)
  const [error, setError] = useState('')
  const [result, setResult] = useState<CheckerTest | null>(null)
  useEffect(() => {
    if (source) {
      setName(id ? source.name : `Copy of ${source.name}`); setSeverity(source.severity); setWait(String(source.for_seconds)); setEscalate(String(source.escalate_after_s)); setPolicy(source.escalation_policy_id ?? '')
      setMessage(source.message); setRecovery(source.send_recovery); setMatchAll(source.match_all); setConditionText(conditionsText(source.conditions)); setRuleset(source.ruleset?.condition ? source.ruleset : emptyRuleset()); setChannelIds(source.channel_ids); setEnabled(source.enabled)
    } else if (example) {
      setName(example.name); setSeverity(example.severity ?? 'warning'); setWait(String(example.wait ?? 300)); setMatchAll(!example.any); setConditionText(example.conditions); setRuleset({ condition: 'AND', rules: example.rules ?? [] })
    }
  }, [source, example, id])
  const type = catalog.data?.entity_types.find(t => t.key === entityType)
  const metrics = useMemo(() => type?.metrics ?? [], [type])
  const allowAttrs = entityType !== 'device' && entityType !== 'port'
  function body() {
    const parsed = parseConditions(conditionText)
    if (parsed.bad) throw new Error(`Each condition needs a metric, a comparison and a value. This line doesn't read: ${parsed.bad}`)
    return { name: name || 'Test', kind: 'checker', entity_type: entityType, severity, for_seconds: Number(wait), escalate_after_s: Number(escalate), escalation_policy_id: policy, enabled, threshold: null, pattern: '', message, send_recovery: recovery, match_all: matchAll, conditions: parsed.conditions, ruleset, channel_ids: channelIds }
  }
  const test = useMutation({
    mutationFn: () => api.post<CheckerTest>('/alert-rules/test', body()),
    onSuccess: data => { setResult(data); setError('') },
    onError: e => { setResult(null); setError(e.message) },
  })
  const save = useMutation({
    mutationFn: () => { const data = { ...body(), name }; return id ? api.patch(`/alert-rules/${id}`, data) : api.post('/alert-rules', data) },
    onSuccess: () => { queryClient.invalidateQueries({ queryKey: ['alert-rules'] }); navigate('/alerts/rules') },
    onError: e => setError(e.message),
  })
  const [deleting, setDeleting] = useState(false)
  const remove = useMutation({
    mutationFn: () => api.delete(`/alert-rules/${id}`),
    onSuccess: () => { queryClient.invalidateQueries({ queryKey: ['alert-rules'] }); navigate('/alerts/rules') },
    onError: e => { setDeleting(false); setError(e.message) },
  })
  function pick(metric: CheckerMetric) {
    setConditionText(text => `${text.trim() ? `${text.trimEnd()}\n` : ''}${metric.key} ${metric.text ? 'eq' : 'gt'} `)
  }
  const close = () => navigate('/alerts/rules')
  const picking = !id && !entityType
  const ready = !(catalog.isPending || (sourceId && rulesQuery.isPending)) && !(id && rulesQuery.data && !source) && !picking
  const drawer = (children: React.ReactNode) => (
    <>
    <Drawer open size="large" onClose={close} onSubmit={ready ? () => { setError(''); save.mutate() } : undefined}
      title={id ? (source?.name ?? 'Edit checker') : 'Add checker'}
      sub={picking ? 'First, what should it watch?' : 'Choose what to watch and what counts as a problem.'}
      footer={ready ? <>
        <button className="btn primary" disabled={save.isPending}>{id ? 'Save checker' : 'Add checker'}</button>
        <button type="button" className="btn" disabled={test.isPending} onClick={() => { setError(''); test.mutate() }}>{test.isPending ? 'Testing…' : 'Test it'}</button>
        <button type="button" className="btn" onClick={close}>Cancel</button>
        {id && <button type="button" className="btn danger" style={{ marginLeft: 'auto' }} onClick={() => setDeleting(true)}><Trash2 size={14} aria-hidden="true" /> Delete checker</button>}
      </> : <button type="button" className="btn" onClick={close}>Cancel</button>}>
      {children}
    </Drawer>
    {/* Outside the drawer's form, where its buttons would save the checker instead. */}
    <Confirm open={deleting} title={`Delete ${source?.name ?? 'this checker'}?`} body="Its active alerts and history are removed too. To pause it instead, turn it off in the list of checkers." confirm="Delete checker" busy={remove.isPending} onConfirm={() => remove.mutate()} onCancel={() => setDeleting(false)} />
    </>
  )
  if (catalog.isPending || (sourceId && rulesQuery.isPending)) return drawer(<p role="status" className="loading">Loading…</p>)
  if (id && rulesQuery.data && !source) return drawer(<div className="notice" role="alert">That checker no longer exists.</div>)
  if (picking && catalog.data) return drawer(<EntityPicker catalog={catalog.data} rules={rulesQuery.data ?? []} />)
  const Icon = entityIcon(entityType)
  return drawer(
    <div className="checker-form">
      {error && <div className="flash" role="alert">{error}</div>}
      <div className="checker-columns">
        <section className="panel">
          <h2 className="panel-title">{id ? 'Checker details' : 'New checker details'}</h2>
          <div className="checker-fields">
            <span className="checker-label">Entity type</span>
            <div className="checker-entity"><Icon size={16} aria-hidden="true" /> {type?.label ?? entityType}{!id && <Link className="dim" to="/alerts/checkers/new">Change</Link>}</div>
            <label className="checker-label" htmlFor="checker-name">Alert name</label>
            <input id="checker-name" className="input" required maxLength={128} value={name} onChange={e => setName(e.target.value)} />
            <label className="checker-label" htmlFor="checker-message">Message</label>
            <textarea id="checker-message" className="input" rows={3} maxLength={500} placeholder="{device} {entity}: {failed}" value={message} onChange={e => setMessage(e.target.value)} />
            <label className="checker-label" htmlFor="checker-delay">Alert delay (s)</label>
            <input id="checker-delay" className="input" required type="number" min={0} max={86400} value={wait} onChange={e => setWait(e.target.value)} />
            <label className="checker-label" htmlFor="checker-policy">If not acknowledged</label>
            <PolicySelect id="checker-policy" value={policy} onChange={setPolicy} />
            {!policy && <>
              <label className="checker-label" htmlFor="checker-repeat">Repeat every (s)</label>
              <input id="checker-repeat" className="input" required type="number" min={0} max={604800} title="Repeats until acknowledged. 0 is off." value={escalate} onChange={e => setEscalate(e.target.value)} />
            </>}
            <label className="checker-label" htmlFor="checker-recovery">Send recovery</label>
            <div><input id="checker-recovery" type="checkbox" checked={recovery} onChange={e => setRecovery(e.target.checked)} /></div>
            <label className="checker-label" htmlFor="checker-severity">Severity</label>
            <select id="checker-severity" className="input" value={severity} onChange={e => setSeverity(e.target.value as AlertRule['severity'])}>
              <option value="critical">Critical</option><option value="serious">Serious</option><option value="warning">Warning</option>
            </select>
            {!!channels.data?.length && (
              <>
                <span className="checker-label">Contacts</span>
                <div className="checker-channels">
                  {channels.data.map(c => <label key={c.id} className="check"><input type="checkbox" checked={channelIds.includes(c.id)} onChange={e => setChannelIds(e.target.checked ? [...channelIds, c.id] : channelIds.filter(x => x !== c.id))} /> {c.name}</label>)}
                  <span className="hint">None ticked means all.</span>
                </div>
              </>
            )}
          </div>
        </section>
        <section className="panel checker-conditions">
          <h2 className="panel-title">Test conditions</h2>
          <select className="input" aria-label="How conditions combine" value={matchAll ? 'all' : 'any'} onChange={e => setMatchAll(e.target.value === 'all')}>
            <option value="all">Require all conditions</option>
            <option value="any">Require any condition</option>
          </select>
          <textarea className="input mono" aria-label="Metric conditions" rows={9} spellCheck={false} placeholder={'Metric conditions, one per line\nin_use_percent gt 80'} value={conditionText} onChange={e => setConditionText(e.target.value)} />
          <p className="hint">Each line is a metric, a comparison and a value. Comparisons: gt ge lt le eq ne match notmatch regexp notregexp in notin between notbetween null notnull. In a match, * is any text and ? is one character. Compare with another metric using @, like @limit_high, or with the last poll using @previous. Observium's names work too.</p>
        </section>
      </div>
      <section className="panel">
        <h2 className="panel-title">Metrics <span className="dim" style={{ fontWeight: 400 }}>Click one to add it</span></h2>
        <MetricTable metrics={metrics} onPick={pick} />
      </section>
      <section className="panel">
        <h2 className="panel-title">Association ruleset</h2>
        <p className="dim">{ruleset.rules?.length ? 'Only what matches these rules is checked.' : `With no rules, this checks every ${(type?.label ?? 'item').toLowerCase()} on every device.`}</p>
        <RulesetEditor node={ruleset} depth={0} onChange={setRuleset} entityLabel={type?.label ?? ''} entityMetrics={metrics} deviceFields={catalog.data?.device_fields ?? []} allowAttrs={allowAttrs} />
      </section>
      {result && (
        <section className="panel" role="status">
          <h2 className="panel-title">Right now</h2>
          <p>This covers {count(result.matched)}, and {count(result.failing)} {result.failing === 1 ? 'would raise an alert' : 'would raise alerts'}. Nothing was saved or sent.</p>
          {result.entries.length > 0 && <EntryTable entries={result.entries.slice(0, 50)} deviceOnly={entityType === 'device'} />}
          {result.entries.length > 50 && <p className="dim">Showing the first 50.</p>}
        </section>
      )}
    </div>,
  )
}

export function conditionSummary(conditions: CheckerCondition[], matchAll: boolean) {
  return conditions.map(c => `${c.metric} ${OP_WORD[c.op] ?? c.op}${c.op === 'null' || c.op === 'notnull' ? '' : ` ${c.value}`}`).join(matchAll ? ' and ' : ' or ')
}

export function CheckerDetail({ canWrite, isAdmin }: { canWrite: boolean; isAdmin: boolean }) {
  const { id = '' } = useParams()
  const data = useQuery({
    queryKey: ['checker-entries', id],
    queryFn: () => api.get<{ rule: AlertRule; matched: number; failing: number; entries: CheckerEntry[] }>(`/alert-rules/${id}/entries`),
    refetchInterval: 30_000,
  })
  const catalog = useQuery({ queryKey: ['checker-catalog'], queryFn: () => api.get<CheckerCatalog>('/alert-rules/catalog'), staleTime: 3_600_000 })
  usePageTitle(data.data?.rule.name ?? 'Checker')
  if (data.isError) return <div className="card empty"><h2>{data.error.message}</h2><Link className="btn" to="/alerts/rules">Back to checkers</Link></div>
  if (!data.data) return <p role="status" className="loading">Loading…</p>
  const { rule, matched, entries } = data.data
  const type = catalog.data?.entity_types.find(t => t.key === rule.entity_type)
  const open = entries.filter(e => e.status === 'firing').length
  return (
    <AlertTabs title={rule.name} sub={`${type?.label ?? rule.entity_type}: ${conditionSummary(rule.conditions, rule.match_all)}`} isAdmin={isAdmin}>
      <section className="panel">
        <h2 className="panel-title">Alert entries
          <span className="ruleset-actions">
            <span className="dim" style={{ fontWeight: 400 }}>{count(matched)} covered, {count(open)} failed</span>
            {canWrite && <Link className="btn small" to={`/alerts/checkers/${rule.id}/edit`}>Edit</Link>}
            {canWrite && <Link className="btn small" to={`/alerts/checkers/new?type=${rule.entity_type}&from=${rule.id}`}>Duplicate</Link>}
          </span>
        </h2>
        {!rule.enabled && <div className="warn" role="status" style={{ marginBottom: 10 }}>This checker is turned off, so it isn't raising anything.</div>}
        {entries.length === 0 ? <p className="dim">Nothing matches this checker's rules right now.</p> : <EntryTable entries={entries} deviceOnly={rule.entity_type === 'device'} />}
        {matched > entries.length && <p className="dim">Showing the first {count(entries.length)}, with problems first.</p>}
      </section>
    </AlertTabs>
  )
}
