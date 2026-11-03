import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Plus, Trash2 } from 'lucide-react'
import { useEffect, useState, type FormEvent } from 'react'
import { Link, useNavigate, useParams } from 'react-router-dom'
import { Status, usePageTitle } from '../components/ui'
import { api } from '../lib/api'
import { ago, count } from '../lib/format'
import type { AlertRule, Channel, CheckerAssociation, CheckerCatalog, CheckerCondition, CheckerEntry, CheckerMetric, CheckerTest } from '../lib/types'

export const OPS: { key: string; label: string; text?: boolean; number?: boolean; noValue?: boolean }[] = [
  { key: 'gt', label: 'is above', number: true },
  { key: 'ge', label: 'is at least', number: true },
  { key: 'lt', label: 'is below', number: true },
  { key: 'le', label: 'is at most', number: true },
  { key: 'eq', label: 'is', number: true, text: true },
  { key: 'ne', label: "isn't", number: true, text: true },
  { key: 'match', label: 'matches, with * as a wildcard', text: true },
  { key: 'notmatch', label: "doesn't match", text: true },
  { key: 'regex', label: 'matches the regular expression', text: true },
  { key: 'notregex', label: "doesn't match the regular expression", text: true },
  { key: 'null', label: 'is empty', noValue: true, number: true, text: true },
  { key: 'notnull', label: "isn't empty", noValue: true, number: true, text: true },
]
const OP_WORD: Record<string, string> = { gt: '>', ge: '≥', lt: '<', le: '≤', eq: 'is', ne: "isn't", match: 'matches', notmatch: "doesn't match", regex: 'matches', notregex: "doesn't match", null: 'is empty', notnull: "isn't empty" }

interface Template {
  label: string
  name: string
  entity_type: string
  severity: AlertRule['severity']
  for_seconds: number
  conditions: CheckerCondition[]
  match_all?: boolean
}

// Starting points. Each is only a filled-in form, to be changed and tested before saving.
const TEMPLATES: Template[] = [
  { label: 'Port is very busy', name: 'Port above 90%', entity_type: 'port', severity: 'warning', for_seconds: 600, match_all: false, conditions: [{ metric: 'in_use_percent', op: 'gt', value: '90' }, { metric: 'out_use_percent', op: 'gt', value: '90' }] },
  { label: 'Port has errors', name: 'Port errors', entity_type: 'port', severity: 'warning', for_seconds: 300, match_all: false, conditions: [{ metric: 'in_errors_rate', op: 'gt', value: '1' }, { metric: 'out_errors_rate', op: 'gt', value: '1' }] },
  { label: 'Port is discarding', name: 'Port discards', entity_type: 'port', severity: 'warning', for_seconds: 300, match_all: false, conditions: [{ metric: 'in_discards_rate', op: 'gt', value: '10' }, { metric: 'out_discards_rate', op: 'gt', value: '10' }] },
  { label: 'Port speed is wrong', name: 'Uplink below 1 Gbps', entity_type: 'port', severity: 'serious', for_seconds: 120, conditions: [{ metric: 'oper_status', op: 'eq', value: 'up' }, { metric: 'speed_bps', op: 'lt', value: '1000000000' }] },
  { label: 'Port is half duplex', name: 'Half duplex port', entity_type: 'port', severity: 'warning', for_seconds: 300, conditions: [{ metric: 'duplex', op: 'eq', value: 'half' }] },
  { label: 'Device restarted', name: 'Device restarted', entity_type: 'device', severity: 'warning', for_seconds: 0, conditions: [{ metric: 'uptime_s', op: 'lt', value: '600' }, { metric: 'status', op: 'eq', value: 'up' }] },
  { label: 'Device is slow to answer', name: 'High latency', entity_type: 'device', severity: 'warning', for_seconds: 300, conditions: [{ metric: 'latency_ms', op: 'gt', value: '100' }] },
  { label: 'Temperature is high', name: 'High temperature', entity_type: 'sensor', severity: 'serious', for_seconds: 300, conditions: [{ metric: 'unit', op: 'eq', value: '°C' }, { metric: 'value', op: 'gt', value: '70' }] },
  { label: 'BGP peer has a problem', name: 'BGP peer problem', entity_type: 'bgp_peer', severity: 'critical', for_seconds: 120, conditions: [{ metric: 'state', op: 'eq', value: 'critical' }] },
  { label: 'Storage is nearly full', name: 'Storage above 90%', entity_type: 'storage', severity: 'warning', for_seconds: 600, conditions: [{ metric: 'value', op: 'gt', value: '90' }] },
]

function ConditionRows({ rows, metrics, onChange, allowAttrs, addLabel }: { rows: CheckerCondition[]; metrics: CheckerMetric[]; onChange: (next: CheckerCondition[]) => void; allowAttrs: boolean; addLabel: string }) {
  const update = (i: number, change: Partial<CheckerCondition>) => onChange(rows.map((row, k) => (k === i ? { ...row, ...change } : row)))
  return (
    <div className="checker-rows">
      {rows.map((row, i) => {
        const metric = metrics.find(m => m.key === row.metric)
        const isAttr = !metric
        const ops = OPS.filter(op => (metric?.text || isAttr ? op.text : op.number))
        const op = OPS.find(o => o.key === row.op)
        return (
          <div className="checker-row" key={i}>
            <select className="input" aria-label="What to test" value={isAttr ? 'attr' : row.metric} onChange={e => update(i, { metric: e.target.value === 'attr' ? 'attr.' : e.target.value })}>
              {metrics.map(m => <option key={m.key} value={m.key}>{m.label}{m.unit ? ` (${m.unit})` : ''}</option>)}
              {allowAttrs && <option value="attr">Another detail…</option>}
            </select>
            {isAttr && <input className="input" aria-label="Detail name" placeholder="Detail, such as port" spellCheck={false} value={row.metric.replace(/^attr\./, '')} onChange={e => update(i, { metric: `attr.${e.target.value}` })} />}
            <select className="input" aria-label="How to compare" value={row.op} onChange={e => update(i, { op: e.target.value })}>
              {ops.map(o => <option key={o.key} value={o.key}>{o.label}</option>)}
            </select>
            {!op?.noValue && <input className="input" aria-label="Value" spellCheck={false} placeholder="Value, or @limit_high" value={row.value} onChange={e => update(i, { value: e.target.value })} />}
            <button type="button" className="btn small" aria-label="Remove this test" onClick={() => onChange(rows.filter((_, k) => k !== i))}><Trash2 size={14} aria-hidden="true" /></button>
          </div>
        )
      })}
      <button type="button" className="btn small" onClick={() => onChange([...rows, { metric: metrics[0]?.key ?? '', op: metrics[0]?.text ? 'eq' : 'gt', value: '' }])}><Plus size={14} aria-hidden="true" /> {addLabel}</button>
    </div>
  )
}

function ValuesText({ entry }: { entry: CheckerEntry }) {
  const shown = Object.entries(entry.values).filter(([, value]) => value !== '')
  return <span className="mono checker-values">{shown.length ? shown.map(([key, value]) => `${key} ${value}`).join(', ') : '–'}</span>
}

const STATUS: Record<CheckerEntry['status'], { kind: 'good' | 'warning' | 'critical' | 'off' | 'serious'; label: string }> = {
  ok: { kind: 'good', label: 'OK' },
  failing: { kind: 'warning', label: 'Failing' },
  pending: { kind: 'warning', label: 'Waiting' },
  firing: { kind: 'critical', label: 'Alerting' },
  ignored: { kind: 'off', label: 'Silenced' },
}

function EntryTable({ entries, deviceOnly }: { entries: CheckerEntry[]; deviceOnly: boolean }) {
  return (
    <div className="tbl">
      <table>
        <thead><tr><th>Status</th><th>Device</th>{!deviceOnly && <th>Item</th>}<th>Values</th><th className="num">Since</th></tr></thead>
        <tbody>
          {entries.map(entry => (
            <tr key={entry.key}>
              <td><Status kind={STATUS[entry.status].kind}>{STATUS[entry.status].label}</Status></td>
              <td className="nw"><Link to={`/devices/${entry.device_id}`}>{entry.device}</Link></td>
              {!deviceOnly && <td>{entry.entity}</td>}
              <td><ValuesText entry={entry} /></td>
              <td className="num nw">{entry.since ? ago(entry.since).replace(' ago', '') : '–'}</td>
            </tr>
          ))}
        </tbody>
      </table>
    </div>
  )
}

export function CheckerEditor() {
  const { id } = useParams()
  const navigate = useNavigate()
  const queryClient = useQueryClient()
  usePageTitle(id ? 'Edit checker' : 'New checker')
  const catalog = useQuery({ queryKey: ['checker-catalog'], queryFn: () => api.get<CheckerCatalog>('/alert-rules/catalog'), staleTime: 3_600_000 })
  const channels = useQuery({ queryKey: ['channels'], queryFn: () => api.get<Channel[]>('/channels'), retry: false })
  const existing = useQuery({ queryKey: ['alert-rules'], queryFn: () => api.get<AlertRule[]>('/alert-rules'), enabled: !!id })
  const rule = existing.data?.find(r => r.id === id)
  const [name, setName] = useState('')
  const [entityType, setEntityType] = useState('port')
  const [severity, setSeverity] = useState<AlertRule['severity']>('warning')
  const [wait, setWait] = useState('300')
  const [escalate, setEscalate] = useState('0')
  const [message, setMessage] = useState('')
  const [recovery, setRecovery] = useState(true)
  const [matchAll, setMatchAll] = useState(true)
  const [conditions, setConditions] = useState<CheckerCondition[]>([{ metric: 'in_use_percent', op: 'gt', value: '90' }])
  const [associations, setAssociations] = useState<CheckerAssociation[]>([])
  const [channelIds, setChannelIds] = useState<string[]>([])
  const [enabled, setEnabled] = useState(true)
  const [error, setError] = useState('')
  const [result, setResult] = useState<CheckerTest | null>(null)
  useEffect(() => {
    if (!rule) return
    setName(rule.name); setEntityType(rule.entity_type); setSeverity(rule.severity); setWait(String(rule.for_seconds)); setEscalate(String(rule.escalate_after_s))
    setMessage(rule.message); setRecovery(rule.send_recovery); setMatchAll(rule.match_all); setConditions(rule.conditions); setAssociations(rule.associations); setChannelIds(rule.channel_ids); setEnabled(rule.enabled)
  }, [rule])
  const type = catalog.data?.entity_types.find(t => t.key === entityType)
  const metrics = type?.metrics ?? []
  const allowAttrs = entityType !== 'device' && entityType !== 'port'
  const body = () => ({ name: name || 'Test', kind: 'checker', entity_type: entityType, severity, for_seconds: Number(wait), escalate_after_s: Number(escalate), enabled, threshold: null, pattern: '', message, send_recovery: recovery, match_all: matchAll, conditions, associations, channel_ids: channelIds })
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
  function applyTemplate(key: string) {
    const template = TEMPLATES.find(t => t.label === key)
    if (!template) return
    setName(template.name); setEntityType(template.entity_type); setSeverity(template.severity); setWait(String(template.for_seconds)); setConditions(template.conditions); setMatchAll(template.match_all ?? true); setResult(null)
  }
  function changeType(next: string) {
    setEntityType(next)
    const first = catalog.data?.entity_types.find(t => t.key === next)?.metrics.find(m => !m.text)
    setConditions(first ? [{ metric: first.key, op: 'gt', value: '' }] : [])
    setAssociations([])
    setResult(null)
  }
  function submit(event: FormEvent) {
    event.preventDefault()
    setError('')
    save.mutate()
  }
  const setAssociation = (i: number, change: Partial<CheckerAssociation>) => setAssociations(associations.map((a, k) => (k === i ? { ...a, ...change } : a)))
  if (id && existing.isPending) return <p role="status">Loading…</p>
  if (id && existing.data && !rule) return <div className="card empty"><h2>That checker no longer exists</h2><Link className="btn" to="/alerts/rules">Back to rules</Link></div>
  return (
    <>
      <div className="head"><h1>{id ? 'Edit checker' : 'New checker'}<span className="sub">Choose what to watch and what counts as a problem</span></h1><Link className="btn" to="/alerts/rules">Back to rules</Link></div>
      <form className="checker-form" onSubmit={submit}>
        {error && <div className="flash" role="alert">{error}</div>}
        {!id && (
          <section className="panel">
            <label className="field">Start from <span className="hint">Optional. It fills in the form, and you can change anything.</span>
              <select className="input" defaultValue="" onChange={e => applyTemplate(e.target.value)}>
                <option value="">Empty</option>
                {TEMPLATES.map(t => <option key={t.label} value={t.label}>{t.label}</option>)}
              </select>
            </label>
          </section>
        )}
        <section className="panel">
          <h2 className="panel-title">Details</h2>
          <div className="row even">
            <label className="field">Name<input className="input" required maxLength={128} value={name} onChange={e => setName(e.target.value)} /></label>
            <label className="field">Watch
              <select className="input" value={entityType} onChange={e => changeType(e.target.value)}>
                {catalog.data?.entity_types.map(t => <option key={t.key} value={t.key}>{t.label}</option>)}
              </select>
            </label>
            <label className="field">Severity
              <select className="input" value={severity} onChange={e => setSeverity(e.target.value as AlertRule['severity'])}>
                <option value="warning">Warning</option><option value="serious">Serious</option><option value="critical">Critical</option>
              </select>
            </label>
          </div>
          <div className="row even">
            <label className="field">Wait before alerting (s) <span className="hint">A problem has to last this long.</span><input className="input" required type="number" min={0} max={86400} value={wait} onChange={e => setWait(e.target.value)} /></label>
            <label className="field">Repeat if not acknowledged (s) <span className="hint">0 is off.</span><input className="input" required type="number" min={0} max={604800} value={escalate} onChange={e => setEscalate(e.target.value)} /></label>
          </div>
          <label className="field">Message <span className="hint">Optional. {'{device}'}, {'{entity}'}, {'{failed}'} and any value, such as {'{in_use_percent}'}, are filled in.</span>
            <input className="input" maxLength={500} value={message} onChange={e => setMessage(e.target.value)} placeholder="{device} {entity}: {failed}" />
          </label>
          <label className="check"><input type="checkbox" checked={recovery} onChange={e => setRecovery(e.target.checked)} /> Send a notification when it clears</label>
          {!!channels.data?.length && (
            <fieldset className="checker-channels">
              <legend>Who hears about it <span className="hint">None ticked means every channel.</span></legend>
              {channels.data.map(c => <label key={c.id} className="check"><input type="checkbox" checked={channelIds.includes(c.id)} onChange={e => setChannelIds(e.target.checked ? [...channelIds, c.id] : channelIds.filter(x => x !== c.id))} /> {c.name}</label>)}
            </fieldset>
          )}
        </section>
        <section className="panel">
          <h2 className="panel-title">It's a problem when</h2>
          <div className="segmented" role="group" aria-label="How conditions combine" style={{ marginBottom: 10 }}>
            <button type="button" aria-pressed={matchAll} onClick={() => setMatchAll(true)}>All of these are true</button>
            <button type="button" aria-pressed={!matchAll} onClick={() => setMatchAll(false)}>Any of these is true</button>
          </div>
          <ConditionRows rows={conditions} metrics={metrics} allowAttrs={allowAttrs} onChange={setConditions} addLabel="Add condition" />
          {allowAttrs && <p className="dim" style={{ marginTop: 8 }}>Compare with a limit you set on the device's Edit page by using @limit_high or @limit_low as the value.</p>}
        </section>
        <section className="panel">
          <h2 className="panel-title">Applies to</h2>
          <p className="dim">{associations.length === 0 ? `All ${(type?.label ?? 'items').toLowerCase()} on all devices. Add a filter to narrow it.` : 'Anything matching at least one of these filters. Everything inside a filter has to match.'}</p>
          {associations.map((a, i) => (
            <div className="checker-assoc" key={i}>
              <div className="checker-assoc-head"><strong>Filter {i + 1}</strong><button type="button" className="btn small" onClick={() => setAssociations(associations.filter((_, k) => k !== i))}>Remove filter</button></div>
              <h3>Devices</h3>
              <ConditionRows rows={a.device} metrics={catalog.data?.device_fields ?? []} allowAttrs={false} onChange={device => setAssociation(i, { device })} addLabel="Add device test" />
              {entityType !== 'device' && (
                <>
                  <h3>{type?.label}</h3>
                  <ConditionRows rows={a.entity} metrics={metrics} allowAttrs={allowAttrs} onChange={entity => setAssociation(i, { entity })} addLabel="Add test" />
                </>
              )}
            </div>
          ))}
          <button type="button" className="btn small" onClick={() => setAssociations([...associations, { device: [], entity: [] }])}><Plus size={14} aria-hidden="true" /> Add filter</button>
        </section>
        {result && (
          <section className="panel" role="status">
            <h2 className="panel-title">Right now</h2>
            <p>This covers {count(result.matched)}, and {count(result.failing)} {result.failing === 1 ? 'would raise an alert' : 'would raise alerts'}. Nothing was saved or sent.</p>
            {result.entries.length > 0 && <EntryTable entries={result.entries.slice(0, 50)} deviceOnly={entityType === 'device'} />}
            {result.entries.length > 50 && <p className="dim">Showing the first 50.</p>}
          </section>
        )}
        <div className="form-actions">
          <button className="btn primary" disabled={save.isPending}>{id ? 'Save checker' : 'Add checker'}</button>
          <button type="button" className="btn" disabled={test.isPending} onClick={() => test.mutate()}>{test.isPending ? 'Testing…' : 'Test it'}</button>
        </div>
      </form>
    </>
  )
}

export function conditionText(conditions: CheckerCondition[], matchAll: boolean) {
  return conditions.map(c => `${c.metric} ${OP_WORD[c.op] ?? c.op}${c.op === 'null' || c.op === 'notnull' ? '' : ` ${c.value}`}`).join(matchAll ? ' and ' : ' or ')
}

export function CheckerDetail({ canWrite }: { canWrite: boolean }) {
  const { id = '' } = useParams()
  const data = useQuery({
    queryKey: ['checker-entries', id],
    queryFn: () => api.get<{ rule: AlertRule; matched: number; failing: number; entries: CheckerEntry[] }>(`/alert-rules/${id}/entries`),
    refetchInterval: 30_000,
  })
  const catalog = useQuery({ queryKey: ['checker-catalog'], queryFn: () => api.get<CheckerCatalog>('/alert-rules/catalog'), staleTime: 3_600_000 })
  usePageTitle(data.data?.rule.name ?? 'Checker')
  if (data.isError) return <div className="card empty"><h2>{data.error.message}</h2><Link className="btn" to="/alerts/rules">Back to rules</Link></div>
  if (!data.data) return <p role="status">Loading…</p>
  const { rule, matched, entries } = data.data
  const type = catalog.data?.entity_types.find(t => t.key === rule.entity_type)
  const open = entries.filter(e => e.status === 'firing').length
  return (
    <>
      <div className="head">
        <h1>{rule.name}<span className="sub">{type?.label ?? rule.entity_type}: {conditionText(rule.conditions, rule.match_all)}</span></h1>
        {canWrite && <Link className="btn" to={`/alerts/checkers/${rule.id}/edit`}>Edit</Link>}
        <Link className="btn" to="/alerts/rules">Back to rules</Link>
      </div>
      <section className="panel">
        <h2 className="panel-title">Entries<span className="dim" style={{ fontWeight: 400 }}>{count(matched)} covered, {count(open)} alerting</span></h2>
        {!rule.enabled && <div className="warn" role="status" style={{ marginBottom: 10 }}>This checker is turned off, so it isn't raising anything.</div>}
        {entries.length === 0 ? <p className="dim">Nothing matches this checker's filters right now.</p> : <EntryTable entries={entries} deviceOnly={rule.entity_type === 'device'} />}
        {matched > entries.length && <p className="dim">Showing the first {count(entries.length)}, with problems first.</p>}
      </section>
    </>
  )
}
