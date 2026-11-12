import { AttentionList } from '../components/Attention'
import { conditionSummary, entityIcon } from './AlertCheckers'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { CircleCheck, CirclePlus, Plus, X } from 'lucide-react'
import { useState, type FormEvent, type ReactNode } from 'react'
import { Link, NavLink, useLocation, useNavigate, useSearchParams } from 'react-router-dom'
import { LogViewer } from '../components/LogViewer'
import { Confirm, Status, usePageTitle } from '../components/ui'
import { api } from '../lib/api'
import { ago, agoShort, count } from '../lib/format'
import type { Alert, AlertRule, Channel, Duty, Problem, RuleKind } from '../lib/types'
import { DutyEditor } from '../components/DutyEditor'
import { Drawer, DrawerDanger } from '../components/Drawer'
import { TemplateEditor } from '../components/TemplateEditor'
import { describeDuty } from '../lib/duty'
import { EscalationPolicies, PolicySelect } from '../components/Escalation'
import { brandName } from '../lib/brand'

const LABEL = { warning: 'Warning', serious: 'Serious', critical: 'Critical' }
const KIND: Record<RuleKind, string> = {
  device_down: 'Device is down',
  snmp_down: 'Device is online but SNMP is not answering',
  entity_state: 'Hardware, routing or other collected item is critical',
  syslog_match: 'A log message contains',
  trap_match: 'An SNMP trap starts with OID',
  check_failed: 'A service check fails',
  device_cpu: 'Device CPU is above',
  port_down: 'A described port is down',
  port_use: 'Port use is above',
  collector_offline: 'A remote collector stops reporting',
  port_anomaly: 'Port traffic is unusual, by standard deviations',
  checker: 'Custom checker',
  service_down: 'A server service is failed or stopped',
  service_restart: 'A server service restarted',
  loop_detected: 'A switching or routing loop is found',
  ddos: 'A DDoS attack is found',
  config_rule: 'A device configuration breaks a rule',
}
const usesPattern = (kind: RuleKind) => kind === 'syslog_match' || kind === 'trap_match'
const usesThreshold = (kind: RuleKind) => kind === 'device_cpu' || kind === 'port_use' || kind === 'port_anomaly'

interface RuleSuggestion { rule_id: string; rule_name: string; alerts: number; unacked: number; for_seconds: number; suggested_for_seconds: number; would_skip: number }

// A wait in words, for a sentence: "7 minutes", "90 seconds".
function waitWords(seconds: number) {
  if (seconds === 0) return 'no time'
  if (seconds % 60 !== 0 || seconds < 120) return `${seconds} seconds`
  return `${seconds / 60} minutes`
}

function waitText(seconds: number) {
  if (seconds === 0) return 'Immediately'
  if (seconds < 120) return `After ${seconds} s`
  return `After ${Math.round(seconds / 60)} min`
}

export const alertSilenced = (a: Alert) => a.ignored_until_ok || (a.ignored_until != null && new Date(a.ignored_until) > new Date())

const SEVERITY_LABEL = { critical: 'Critical', serious: 'Serious', warning: 'Warning' } as const

// Where an alert stands. New is the one that still needs someone.
export function alertState(a: Alert): { key: 'new' | 'acked' | 'silenced' | 'waiting'; label: string } {
  if (alertSilenced(a)) return { key: 'silenced', label: 'Silenced' }
  if (a.state === 'pending') return { key: 'waiting', label: 'Confirming' }
  if (a.acked_at) return { key: 'acked', label: 'Acknowledged' }
  return { key: 'new', label: 'New' }
}

export function AlertTable({ alerts, canAck, hideDevice, selectable }: { alerts: Alert[]; canAck: boolean; hideDevice?: boolean; selectable?: boolean }) {
  const queryClient = useQueryClient()
  const refresh = () => {
    queryClient.invalidateQueries({ queryKey: ['alerts'] })
    queryClient.invalidateQueries({ queryKey: ['alerts-open'] })
    queryClient.invalidateQueries({ queryKey: ['device-alerts'] })
  }
  const silenceBody = (choice: string) => (choice === 'ok' ? { until_ok: true } : choice === 'off' ? {} : { until: new Date(Date.now() + Number(choice) * 3_600_000).toISOString() })
  const ack = useMutation({ mutationFn: (id: string) => api.post(`/alerts/${id}/ack`), onSettled: refresh })
  const silence = useMutation({ mutationFn: ({ id, choice }: { id: string; choice: string }) => api.post(`/alerts/${id}/ignore`, silenceBody(choice)), onSettled: refresh })
  const [picked, setPicked] = useState<Set<string>>(new Set())
  const chosen = alerts.filter(a => picked.has(a.id))
  const bulk = useMutation({
    mutationFn: async ({ action, choice }: { action: 'ack' | 'silence'; choice?: string }) => {
      for (const a of chosen) {
        if (action === 'ack' && !a.acked_at) await api.post(`/alerts/${a.id}/ack`)
        if (action === 'silence') await api.post(`/alerts/${a.id}/ignore`, silenceBody(choice ?? 'ok'))
      }
    },
    onSuccess: () => setPicked(new Set()),
    onSettled: refresh,
  })
  const toggle = (id: string) => setPicked(previous => {
    const next = new Set(previous)
    if (next.has(id)) next.delete(id)
    else next.add(id)
    return next
  })
  const allPicked = alerts.length > 0 && chosen.length === alerts.length
  const showPick = selectable && canAck
  return (
    <div className="tbl">
      {silence.isError && <div className="flash" role="alert" style={{ marginBottom: 10 }}>{silence.error.message}</div>}
      {ack.isError && <div className="flash" role="alert" style={{ marginBottom: 10 }}>{ack.error.message}</div>}
      {bulk.isError && <div className="flash" role="alert" style={{ marginBottom: 10 }}>{bulk.error.message}</div>}
      {showPick && chosen.length > 0 && (
        <div className="ipam-bulk" role="group" aria-label="Change selected alerts">
          <strong>{chosen.length} selected</strong>
          <button type="button" className="btn primary small" disabled={bulk.isPending} onClick={() => bulk.mutate({ action: 'ack' })}>Acknowledge</button>
          <label><span className="sr-label">Silence selected</span>
            <select className="btn small" value="" disabled={bulk.isPending} onChange={e => e.target.value && bulk.mutate({ action: 'silence', choice: e.target.value })}>
              <option value="">Silence…</option><option value="ok">Until it clears</option><option value="1">1 hour</option><option value="4">4 hours</option><option value="24">24 hours</option><option value="off">Notify again</option>
            </select>
          </label>
          <button type="button" className="btn small" onClick={() => setPicked(new Set())}>Clear</button>
        </div>
      )}
      <table className="alert-entries">
        <thead><tr>
          {showPick && <th className="ipam-select"><label><span className="sr-label">Select all</span><input type="checkbox" checked={allPicked} onChange={() => setPicked(allPicked ? new Set() : new Set(alerts.map(a => a.id)))} /></label></th>}
          <th>Severity</th>{!hideDevice && <th>Device</th>}<th>What</th><th>Alert</th><th>State</th><th className="num">For</th><th className="num">Checked</th><th />
        </tr></thead>
        <tbody>
          {alerts.map(a => {
            const Icon = entityIcon(a.entity_type)
            const silenced = alertSilenced(a)
            const state = alertState(a)
            const entity = a.entity_name || (a.entity_type === 'device' ? a.device_name : '') || '–'
            const since = a.fired_at ?? a.started_at
            return (
              <tr key={a.id} className={`alert-row ${a.severity} state-${state.key}`}>
                {showPick && <td className="ipam-select"><input type="checkbox" aria-label={`Select ${a.message}`} checked={picked.has(a.id)} onChange={() => toggle(a.id)} /></td>}
                <td className="nw"><Status kind={a.severity}>{SEVERITY_LABEL[a.severity]}</Status></td>
                {!hideDevice && <td className="nw">{a.device_id ? <Link to={`/devices/${a.device_id}`}>{a.device_name}</Link> : a.device_name}</td>}
                <td>
                  <span className="alert-entity"><Icon size={15} aria-hidden="true" />
                    {a.entity_type === 'port' && a.device_id ? <Link to={`/devices/${a.device_id}/ports/${a.entity_key}`}>{entity}</Link> : entity}
                  </span>
                  <div className="dim alert-message">{a.message}</div>
                </td>
                <td className="nw">{a.rule_kind === 'checker' ? <Link to={`/alerts/checkers/${a.rule_id}`}>{a.rule_name}</Link> : a.rule_name}</td>
                <td className="nw"><span className={`alert-state ${state.key}`} title={a.acked_at ? `Acknowledged by ${a.acked_by}` : undefined}>{state.label}</span></td>
                <td className="num nw" title={new Date(since).toLocaleString()}>{agoShort(since)}</td>
                <td className="num nw dim" title={a.checked_at ? new Date(a.checked_at).toLocaleString() : undefined}>{a.checked_at ? agoShort(a.checked_at) : '–'}</td>
                <td className="num nw"><div className="alert-actions">
                  {a.acked_at
                    ? <span className="dim" title={`Acknowledged by ${a.acked_by}`}><CircleCheck size={16} aria-label={`Acknowledged by ${a.acked_by}`} /></span>
                    : canAck && <button type="button" className="icon-button" title="Acknowledge" aria-label={`Acknowledge ${a.message}`} disabled={ack.isPending} onClick={() => ack.mutate(a.id)}><CircleCheck size={16} aria-hidden="true" /></button>}
                  {canAck && (
                    <select className="btn small silence" aria-label={`Silence notifications about ${a.message}`} value="" disabled={silence.isPending} onChange={e => e.target.value && silence.mutate({ id: a.id, choice: e.target.value })}>
                      <option value="">{silenced ? (a.ignored_until_ok ? 'Until it clears' : 'For now') : 'Silence…'}</option>
                      {silenced ? <option value="off">Notify again</option> : <><option value="ok">Until it clears</option><option value="1">1 hour</option><option value="4">4 hours</option><option value="24">24 hours</option></>}
                    </select>
                  )}
                </div></td>
              </tr>
            )
          })}
        </tbody>
      </table>
    </div>
  )
}

export function AlertTabs({ children, title, sub, isAdmin }: { children: ReactNode; title: string; sub: string; isAdmin?: boolean }) {
  const inSettings = useLocation().pathname.startsWith('/settings')
  // Response actions are for people who may approve them: operators, or a role that says so.
  const who = useQuery<{ role: string; scoped?: boolean; permissions?: string[] | null } | null>({ queryKey: ['me'], enabled: false }).data
  const canActions = !!who && !who.scoped && (who.role !== 'viewer' || !!who.permissions?.includes('actions.approve'))
  return (
    <>
      <div className="head"><h1>{title}<span className="sub">{sub}</span></h1></div>
      {!inSettings && (
        <nav className="tabs alert-tabs" aria-label="Alert sections">
          <NavLink to="/alerts" end>Alerts</NavLink>
          <NavLink to="/alerts/rules">Alert checkers</NavLink>
          <NavLink to="/alerts/log">Alert logging</NavLink>
          <NavLink to="/alerts/syslog">Syslog rules</NavLink>
          {isAdmin !== false && <NavLink to="/alerts/contacts">Contacts</NavLink>}
          {canActions && <NavLink to="/alerts/actions">Actions</NavLink>}
          <span className="alert-tabs-add">
            <Link to="/alerts/syslog"><CirclePlus size={15} aria-hidden="true" /> Add syslog rule</Link>
            <Link to="/alerts/checkers/new"><CirclePlus size={15} aria-hidden="true" /> Add checker</Link>
          </span>
        </nav>
      )}
      {children}
    </>
  )
}

export function AlertLogPage({ isAdmin }: { isAdmin: boolean }) {
  usePageTitle('Alert logging')
  return <AlertTabs title="Alerts" sub="Every alert that has been raised, and what became of it." isAdmin={isAdmin}><LogViewer kind="alerts" /></AlertTabs>
}

const STATUS_FILTERS = [['open', 'Needs action'], ['new', 'New only'], ['acked', 'Acknowledged'], ['silenced', 'Silenced'], ['waiting', 'Confirming'], ['all', 'All']] as const
// A port that has been down this long is usually not news.
const OLD_PORT_MS = 7 * 24 * 3_600_000

const TYPE_LABEL: Record<string, string> = { device: 'Devices', port: 'Ports', sensor: 'Sensors', status: 'Status', processor: 'Processors', memory: 'Memory', storage: 'Storage', bgp_peer: 'BGP peers', syslog_match: 'Syslog', trap_match: 'Traps', check_failed: 'Service checks', collector_offline: 'Collectors', service: 'Services', loop_detected: 'Loops', ddos: 'DDoS', config_rule: 'Configuration' }

export function Alerts({ canWrite }: { canWrite: boolean }) {
  usePageTitle('What needs attention')
  const open = useQuery({ queryKey: ['alerts-open'], queryFn: () => api.get<Alert[]>('/alerts?open=1'), refetchInterval: 15_000 })
  const problems = useQuery({ queryKey: ['problems', 'attention'], queryFn: () => api.get<Problem[]>('/problems'), refetchInterval: 30_000 })
  const me = useQuery<{ role: string; scoped?: boolean; permissions?: string[] | null } | null>({ queryKey: ['me'], enabled: false })
  const [params, setParams] = useSearchParams()
  const view = params.get('view') === 'list' ? 'list' : 'grouped'
  // The overview's alert ring links here with a severity.
  const severity = ['critical', 'serious', 'warning'].includes(params.get('severity') ?? '') ? params.get('severity') : null
  const keep = (next: Record<string, string>) => setParams(severity ? { ...next, severity } : next, { replace: true })
  const [type, setType] = useState('')
  const [status, setStatus] = useState<(typeof STATUS_FILTERS)[number][0]>('open')
  const [hideOld, setHideOld] = useState(false)
  const list = open.data ?? []
  const [now] = useState(() => Date.now())
  const isOldPort = (a: Alert) => a.entity_type === 'port' && now - new Date(a.fired_at ?? a.started_at).getTime() > OLD_PORT_MS
  const hidden = hideOld ? list.filter(isOldPort).length : 0
  const byStatus = list.filter(a => {
    if (severity && a.severity !== severity) return false
    if (hideOld && isOldPort(a)) return false
    const state = alertState(a).key
    if (status === 'all') return true
    if (status === 'open') return state === 'new' || state === 'waiting'
    return state === status
  })
  const types = [...new Set(list.map(a => a.entity_type))].sort()
  const shown = byStatus.filter(a => !type || a.entity_type === type)
  // Problems are about the same things, so they only show where they fit what's been asked for.
  const showProblems = !type && (status === 'open' || status === 'new' || status === 'all')
  const problemList = showProblems ? (problems.data ?? []).filter(p => !severity || p.severity === severity) : []
  const nothing = shown.length === 0 && problemList.length === 0
  return (
    <AlertTabs title="What needs attention" sub={`Problems ${brandName()} has worked out, and alerts, most urgent first.`} isAdmin={me.data?.role === 'admin' || (!me.data?.scoped && !!me.data?.permissions?.includes('notifications.manage'))}>
      <div className="alert-filter panel">
        <div className="segmented" role="group" aria-label="Show as">
          <button type="button" aria-pressed={view === 'grouped'} onClick={() => keep({})}>Grouped</button>
          <button type="button" aria-pressed={view === 'list'} onClick={() => keep({ view: 'list' })}>Every alert</button>
        </div>
        <div className="segmented" role="group" aria-label="Alert type">
          <button type="button" aria-pressed={type === ''} onClick={() => setType('')}>All <small>{byStatus.length}</small></button>
          {types.map(t => {
            const Icon = entityIcon(t)
            return <button type="button" key={t} aria-pressed={type === t} onClick={() => setType(t)}><Icon size={14} aria-hidden="true" /> {TYPE_LABEL[t] ?? t.replaceAll('_', ' ')} <small>{byStatus.filter(a => a.entity_type === t).length}</small></button>
          })}
        </div>
        <label className="ipam-check attention-hide" title="Ports that have been down for over a week are often not news."><input type="checkbox" checked={hideOld} onChange={e => setHideOld(e.target.checked)} /> Hide ports down over a week{hidden > 0 ? ` (${hidden})` : ''}</label>
        {severity && <span className="filter-chip">Only {severity} <button type="button" aria-label="Show every severity" onClick={() => setParams(view === 'list' ? { view: 'list' } : {}, { replace: true })}><X size={13} aria-hidden="true" /></button></span>}
        <select className="btn alert-status-filter" aria-label="Filter by status" value={status} onChange={e => setStatus(e.target.value as typeof status)}>
          {STATUS_FILTERS.map(([key, label]) => <option key={key} value={key}>{label}</option>)}
        </select>
      </div>
      <section className="panel">
        {open.isError && <div className="notice" role="alert">{open.error.message}</div>}
        {problems.isError && <div className="notice" role="alert">{problems.error.message}</div>}
        {open.isPending && <p role="status" className="loading">Loading…</p>}
        {open.data && nothing && <div className="empty"><h2>{status === 'open' ? 'Nothing needs attention' : 'Nothing matches that filter'}</h2><p>{status === 'open' ? 'New problems and alerts appear here as soon as they happen.' : 'Try a different filter.'}</p></div>}
        {!nothing && view === 'grouped' && <AttentionList problems={problemList} alerts={shown} canAck={canWrite} />}
        {!nothing && view === 'list' && (shown.length > 0 ? <AlertTable alerts={shown} canAck={canWrite} selectable /> : <p className="dim">Only problems match this. Choose Grouped to see them.</p>)}
      </section>
      <p className="dim attention-foot"><Link to="/problems">Check for problems now, or see resolved ones</Link></p>
    </AlertTabs>
  )
}

function RuleForm({ rule, onDone, syslog }: { rule?: AlertRule; onDone: () => void; syslog?: boolean }) {
  const queryClient = useQueryClient()
  const [name, setName] = useState(rule?.name ?? '')
  const [kind, setKind] = useState<RuleKind>(rule?.kind ?? (syslog ? 'syslog_match' : 'port_use'))
  const [threshold, setThreshold] = useState(String(rule?.threshold ?? 80))
  const [wait, setWait] = useState(String(rule?.for_seconds ?? 300))
  const [severity, setSeverity] = useState<AlertRule['severity']>(rule?.severity ?? 'warning')
  const [escalate, setEscalate] = useState(String(rule?.escalate_after_s ?? 0))
  const [policy, setPolicy] = useState(rule?.escalation_policy_id ?? '')
  const [pattern, setPattern] = useState(rule?.pattern ?? '')
  const [preview, setPreview] = useState<string[] | null>(null)
  const body = () => ({ name: name || 'Preview', kind, threshold: usesThreshold(kind) ? Number(threshold) : null, for_seconds: Number(wait), severity, enabled: rule?.enabled ?? true, escalate_after_s: Number(escalate), escalation_policy_id: policy, pattern: usesPattern(kind) ? pattern : '' })
  const runPreview = useMutation({
    mutationFn: () => api.post<{ matches: string[] }>('/alert-rules/preview', body()),
    onSuccess: result => { setPreview(result.matches); setError('') },
    onError: e => { setPreview(null); setError(e.message) },
  })
  const [error, setError] = useState('')
  const save = useMutation({
    mutationFn: () => {
      const data = { ...body(), name }
      return rule ? api.patch(`/alert-rules/${rule.id}`, data) : api.post('/alert-rules', data)
    },
    onSuccess: () => {
      queryClient.invalidateQueries({ queryKey: ['alert-rules'] })
      onDone()
    },
    onError: e => setError(e.message),
  })
  function submit(event: FormEvent) {
    event.preventDefault()
    setError('')
    save.mutate()
  }
  return (
    <form className="form" onSubmit={submit}>
      {error && <div className="flash" role="alert">{error}</div>}
      <label className="field">Name<input className="input" required maxLength={128} value={name} onChange={e => setName(e.target.value)} /></label>
      <div className="row even">
        {!syslog && <label className="field">Alert when
          <select className="input" value={kind} onChange={e => setKind(e.target.value as RuleKind)}>
            {Object.entries(KIND).filter(([k]) => k !== 'checker').map(([k, text]) => <option key={k} value={k}>{text}</option>)}
          </select>
        </label>}
        {usesPattern(kind) && <label className="field">{kind === 'trap_match' ? 'OID' : 'Text'}<input className="input" required maxLength={200} spellCheck={false} value={pattern} onChange={e => setPattern(e.target.value)} /></label>}
        {usesThreshold(kind) && <label className="field">Percent<input className="input" required type="number" min={1} max={100} value={threshold} onChange={e => setThreshold(e.target.value)} /></label>}
      </div>
      <div className="row even">
        <label className="field">{usesPattern(kind) ? 'Look back over (s)' : 'Wait before alerting (s)'}<input className="input" required type="number" min={0} max={86400} value={wait} onChange={e => setWait(e.target.value)} /></label>
        <label className="field">Severity
          <select className="input" value={severity} onChange={e => setSeverity(e.target.value as AlertRule['severity'])}>
            {Object.entries(LABEL).map(([k, text]) => <option key={k} value={k}>{text}</option>)}
          </select>
        </label>
      </div>
      <label className="field">If nobody acknowledges it <span className="hint">A policy tells more people step by step. Policies are set up under Contacts.</span>
        <PolicySelect value={policy} onChange={setPolicy} />
      </label>
      {!policy && (
        <label className="field">Or repeat it every (s)
          <input className="input" required type="number" min={0} max={604800} value={escalate} onChange={e => setEscalate(e.target.value)} />
          <span className="hint">0 is off. Otherwise it repeats at this interval, and also reaches escalation-only channels.</span>
        </label>
      )}
      {preview && (
        <div className="saved" role="status">
          {preview.length === 0 ? 'Nothing matches this rule right now.' : <>Right now this would catch {preview.length}:<ul style={{ margin: '6px 0 0', paddingLeft: 18 }}>{preview.slice(0, 10).map(m => <li key={m}>{m}</li>)}</ul></>}
        </div>
      )}
      <div className="form-actions">
        <button className="btn primary" disabled={save.isPending}>{rule ? 'Save rule' : 'Add rule'}</button>
        <button type="button" className="btn" disabled={runPreview.isPending} onClick={() => runPreview.mutate()}>Preview</button>
        <button type="button" className="btn" onClick={onDone}>Cancel</button>
      </div>
    </form>
  )
}

export function AlertRules({ canWrite, isAdmin, syslog }: { canWrite: boolean; isAdmin: boolean; syslog?: boolean }) {
  usePageTitle(syslog ? 'Syslog rules' : 'Alert checkers')
  const queryClient = useQueryClient()
  const rules = useQuery({ queryKey: ['alert-rules'], queryFn: () => api.get<AlertRule[]>('/alert-rules'), refetchInterval: 30_000 })
  const [editing, setEditing] = useState<AlertRule | null>(null)
  const [adding, setAdding] = useState(false)
  const [deleting, setDeleting] = useState<AlertRule | null>(null)
  const navigate = useNavigate()
  // Checkers have their own editor; simple and syslog rules open beside the list.
  const open = (r: AlertRule) => { if (r.kind === 'checker') navigate(canWrite ? `/alerts/checkers/${r.id}/edit` : `/alerts/checkers/${r.id}`); else if (canWrite) setEditing(r) }
  const refresh = () => queryClient.invalidateQueries({ queryKey: ['alert-rules'] })
  const shownRules = (rules.data ?? []).filter(r => (r.kind === 'syslog_match') === !!syslog)
  const toggle = useMutation({
    mutationFn: (r: AlertRule) => api.patch(`/alert-rules/${r.id}`, { ...r, enabled: !r.enabled }),
    onSuccess: refresh,
  })
  const remove = useMutation({
    mutationFn: (r: AlertRule) => api.delete(`/alert-rules/${r.id}`),
    onSuccess: () => { setDeleting(null); refresh() },
    onError: () => setDeleting(null),
  })
  // Rules that mostly fire for problems that clear by themselves, worked out from 30 days of alerts.
  const suggestions = useQuery({ queryKey: ['alert-rule-suggestions'], queryFn: () => api.get<RuleSuggestion[]>('/alert-rules/suggestions'), enabled: !syslog, staleTime: 300_000 })
  const applySuggestion = useMutation({
    mutationFn: (s: RuleSuggestion) => {
      const rule = rules.data?.find(r => r.id === s.rule_id)
      if (!rule) throw new Error('That rule no longer exists.')
      return api.patch(`/alert-rules/${rule.id}`, { ...rule, for_seconds: s.suggested_for_seconds })
    },
    onSuccess: () => { refresh(); queryClient.invalidateQueries({ queryKey: ['alert-rule-suggestions'] }) },
  })
  const [dismissed, setDismissed] = useState<string[]>([])
  const shownSuggestions = (suggestions.data ?? []).filter(s => !dismissed.includes(s.rule_id))
  return (
    <AlertTabs title="Alerts" sub={syslog ? 'Alert when a log message contains certain text.' : 'Checkers decide what counts as a problem.'} isAdmin={isAdmin}>
      {!syslog && shownSuggestions.length > 0 && (
        <section className="rule-suggestions" aria-label="Suggestions">
          <h2 className="escalation-title">Rules that could be quieter</h2>
          {applySuggestion.isError && <div className="flash" role="alert">{applySuggestion.error.message}</div>}
          <ul className="problems">
            {shownSuggestions.map(s => (
              <li key={s.rule_id} className="problem">
                <div className="problem-head">
                  <strong>{s.rule_name}</strong>
                  {canWrite && <button type="button" className="btn small primary" disabled={applySuggestion.isPending} onClick={() => applySuggestion.mutate(s)}>Wait {waitWords(s.suggested_for_seconds)}</button>}
                  <button type="button" className="btn small" onClick={() => setDismissed([...dismissed, s.rule_id])}>Not now</button>
                </div>
                <p>It fired {count(s.alerts)} times in the last 30 days, and {count(s.would_skip)} of those cleared by themselves within {waitWords(s.suggested_for_seconds - s.for_seconds)} with nobody acknowledging them. Waiting {waitWords(s.suggested_for_seconds)} before alerting, instead of {waitWords(s.for_seconds)}, would have spared those and still raised the other {count(s.alerts - s.would_skip)}.</p>
              </li>
            ))}
          </ul>
        </section>
      )}
      {canWrite && (
        <div className="list-tools">
          <span />
          <div className="actions">
            <button type="button" className="btn primary" onClick={() => { setEditing(null); setAdding(true) }}><Plus size={15} aria-hidden="true" /> {syslog ? 'Add syslog rule' : 'Add simple rule'}</button>
          </div>
        </div>
      )}
      {(toggle.isError || remove.isError) && <div className="flash" role="alert" style={{ marginBottom: 10 }}>{(toggle.error ?? remove.error)?.message}</div>}
      {rules.isError && <div className="notice" role="alert">{rules.error.message}</div>}
      {rules.data && (
        <ul className="slist" aria-label={syslog ? 'Syslog rules' : 'Checkers'}>
          {shownRules.length === 0 && <li className="slist-empty">{syslog ? 'No syslog rules. Add one to be alerted when a device logs certain text.' : "No checkers. New problems won't raise alerts until you add one."}</li>}
          {shownRules.map(r => (
            <li key={r.id} className={r.enabled ? 'slist-row' : 'slist-row off'} onClick={() => open(r)}>
              <div><span className="slist-name">{r.name}</span><span className="slist-sub">{r.kind === 'checker' ? <>{r.entity_type}: <span className="mono">{conditionSummary(r.conditions, r.match_all)}</span></> : <>{KIND[r.kind]}{usesThreshold(r.kind) && ` ${r.threshold}%`}</>}</span></div>
              <div className="slist-facts">{LABEL[r.severity]}, {waitText(r.for_seconds)}</div>
              <div className="slist-flags">
                {!r.enabled && <span className="flag off">Off</span>}
                {r.open_alerts > 0 && <span className="flag warn">{count(r.open_alerts)} active</span>}
              </div>
              <div className="slist-side" onClick={e => e.stopPropagation()}>
                {canWrite && <button type="button" className="btn small" disabled={toggle.isPending} onClick={() => toggle.mutate(r)}>{r.enabled ? 'Turn off' : 'Turn on'}</button>}
                {canWrite && <button type="button" className="btn small" onClick={() => open(r)}>Edit</button>}
              </div>
            </li>
          ))}
        </ul>
      )}
      <Drawer wide open={adding || !!editing} onClose={() => { setAdding(false); setEditing(null) }} title={editing ? editing.name : syslog ? 'Add syslog rule' : 'Add simple rule'}
        sub={syslog ? 'An alert when a device logs a message containing this text.' : 'A ready-made condition. For anything else, add a checker.'}>
        {(adding || editing) && <RuleForm key={editing?.id ?? 'new'} rule={editing ?? undefined} syslog={syslog} onDone={() => { setAdding(false); setEditing(null) }} />}
        {editing && <DrawerDanger><button type="button" className="btn danger" onClick={() => { setDeleting(editing); setEditing(null) }}>Delete rule</button></DrawerDanger>}
      </Drawer>
      <Confirm open={!!deleting} title={`Delete ${deleting?.name}?`} body="Its active alerts and history are removed too." confirm="Delete rule" busy={remove.isPending} onConfirm={() => deleting && remove.mutate(deleting)} onCancel={() => setDeleting(null)} />
    </AlertTabs>
  )
}

const KINDS = { push: 'App notification', email: 'Email', webhook: 'Webhook', slack: 'Slack or Teams webhook', telegram: 'Telegram', ntfy: 'ntfy', pagerduty: 'PagerDuty', servicenow: 'ServiceNow', jira: 'Jira', splunk: 'Splunk', kafka: 'Kafka' } as const
// Each of these has several settings, entered together as JSON.
const JSON_SETTINGS: Record<string, string> = {
  servicenow: 'JSON with url, username and password.',
  jira: 'JSON with url, username, password (an API token), project and issue_type.',
  splunk: 'JSON with url and token, the HTTP Event Collector token.',
  kafka: 'JSON with brokers (host:port, separated by commas), topic and use_tls, and username and password for SASL PLAIN.',
}

function ChannelDialog({ channel, onClose, onTest, onToggle, onDelete, testing }: { channel: Channel; onClose: () => void; onTest: () => void; onToggle: () => void; onDelete: () => void; testing: boolean }) {
  const [name, setName] = useState(channel.name)
  const [minSeverity, setMinSeverity] = useState(channel.min_severity)
  const [escalationOnly, setEscalationOnly] = useState(channel.escalation_only)
  const [duty, setDuty] = useState<Duty | null>(channel.duty)
  // Sent only when changed, so a template kept in older settings isn't wiped by an edit.
  const [template, setTemplate] = useState<string | null>(null)
  const [replace, setReplace] = useState(false)
  const [settings, setSettings] = useState('')
  const [error, setError] = useState('')
  const save = useMutation({
    mutationFn: () => {
      const config = !replace ? undefined : channel.kind === 'telegram' ? { bot_token: settings.split(' ')[0], chat_id: settings.split(' ')[1] ?? '' } : channel.kind === 'email' || JSON_SETTINGS[channel.kind] ? JSON.parse(settings) : channel.kind === 'pagerduty' ? { routing_key: settings } : { url: settings }
      return api.patch(`/channels/${channel.id}`, { name, min_severity: minSeverity, enabled: channel.enabled, escalation_only: escalationOnly, duty, config, ...(template !== null ? { template } : {}) })
    },
    onSuccess: onClose,
    onError: e => setError(e instanceof SyntaxError ? "Those settings aren't valid JSON." : e.message),
  })
  const help = channel.kind === 'telegram' ? 'Bot token, a space, then the chat ID.' : channel.kind === 'email' ? 'JSON with smtp_host, smtp_port, username, password, from and to.' : channel.kind === 'pagerduty' ? 'The routing key.' : JSON_SETTINGS[channel.kind] ?? 'The full address.'
  return (
    <Drawer open onClose={onClose} onSubmit={() => { setError(''); save.mutate() }} title={channel.name}
      sub={`${KINDS[channel.kind]} to ${channel.target}`}
      footer={<><button className="btn primary" disabled={save.isPending}>Save changes</button><button type="button" className="btn" onClick={onClose}>Cancel</button></>}>
        {error && <div className="flash" role="alert">{error}</div>}
        <label className="field">Name<input className="input" required maxLength={128} value={name} onChange={e => setName(e.target.value)} /></label>
        <label className="field">Send alerts of at least
          <select className="input" value={minSeverity} onChange={e => setMinSeverity(e.target.value as Channel['min_severity'])}>
            {Object.entries(LABEL).map(([k, text]) => <option key={k} value={k}>{text}</option>)}
          </select>
        </label>
        <label className="check"><input type="checkbox" checked={escalationOnly} onChange={e => setEscalationOnly(e.target.checked)} /> Escalations only</label>
        <DutyEditor value={duty} onChange={setDuty} />
        {channel.kind !== 'webhook' && channel.kind !== 'push' && <TemplateEditor value={template ?? channel.template ?? ''} onChange={setTemplate} />}
        {channel.kind !== 'push' && <label className="check"><input type="checkbox" checked={replace} onChange={e => setReplace(e.target.checked)} /> Replace connection settings</label>}
        {replace && <label className="field">New settings<input className="input" type="password" required autoComplete="off" value={settings} onChange={e => setSettings(e.target.value)} /><span className="hint">{help}</span></label>}
        <DrawerDanger>
          <button type="button" className="btn" disabled={testing} onClick={onTest}>Send a test</button>
          <button type="button" className="btn" onClick={onToggle}>{channel.enabled ? 'Turn off' : 'Turn on'}</button>
          <button type="button" className="btn danger" onClick={onDelete}>Delete channel</button>
        </DrawerDanger>
    </Drawer>
  )
}

// Who hears new alerts right now, and a warning when nobody does.
function OnCallNow({ channels }: { channels: Channel[] }) {
  const live = channels.filter(c => c.enabled && !c.escalation_only)
  const now = live.filter(c => !c.duty || c.on_duty_now)
  if (!channels.some(c => c.duty)) return null
  return (
    <p className={now.length ? 'on-call-now' : 'on-call-now none'} role="status">
      {now.length ? <>On call now: <strong>{now.map(c => c.name).join(', ')}</strong></> : `Nobody is on call now: new alerts show in ${brandName()} but go to no channel.`}
    </p>
  )
}

export function Channels() {
  usePageTitle('Notifications')
  const queryClient = useQueryClient()
  const channels = useQuery({ queryKey: ['channels'], queryFn: () => api.get<Channel[]>('/channels'), refetchInterval: 30_000 })
  const [kind, setKind] = useState<Channel['kind']>('email')
  const [name, setName] = useState('')
  const [minSeverity, setMinSeverity] = useState<Channel['min_severity']>('warning')
  const [escalationOnly, setEscalationOnly] = useState(false)
  const [duty, setDuty] = useState<Duty | null>(null)
  const [template, setTemplate] = useState('')
  const [editing, setEditing] = useState<Channel | null>(null)
  const [adding, setAdding] = useState(false)
  const [url, setUrl] = useState('')
  const [signing, setSigning] = useState('')
  const [botToken, setBotToken] = useState('')
  const [chatId, setChatId] = useState('')
  const [smtpHost, setSmtpHost] = useState('')
  const [smtpPort, setSmtpPort] = useState('587')
  const [username, setUsername] = useState('')
  const [password, setPassword] = useState('')
  const [from, setFrom] = useState('')
  const [to, setTo] = useState('')
  const [error, setError] = useState('')
  const [notice, setNotice] = useState('')
  const [deleting, setDeleting] = useState<Channel | null>(null)
  const refresh = () => queryClient.invalidateQueries({ queryKey: ['channels'] })

  const [jsonSettings, setJsonSettings] = useState('')
  const create = useMutation({
    mutationFn: () => {
      const config = kind === 'push' ? {} : JSON_SETTINGS[kind] ? JSON.parse(jsonSettings) : kind === 'email'
        ? { smtp_host: smtpHost, smtp_port: Number(smtpPort), username, password, from, to }
        : kind === 'telegram' ? { bot_token: botToken, chat_id: chatId }
        : kind === 'pagerduty' ? { routing_key: botToken }
        : { url, secret: kind === 'webhook' ? signing : '' }
      return api.post('/channels', { name, kind, min_severity: minSeverity, escalation_only: escalationOnly, duty, template, config })
    },
    onSuccess: () => {
      setName(''); setUrl(''); setSigning(''); setBotToken(''); setChatId(''); setPassword(''); setJsonSettings(''); setError('')
      setAdding(false)
      refresh()
    },
    onError: e => setError(e instanceof SyntaxError ? "Those settings aren't valid JSON." : e.message),
  })
  const test = useMutation({
    mutationFn: (c: Channel) => api.post(`/channels/${c.id}/test`),
    onSuccess: (_d, c) => { setNotice(`Test sent to ${c.name}.`); refresh() },
    onError: e => { setNotice(e.message); refresh() },
  })
  const toggle = useMutation({ mutationFn: (c: Channel) => api.patch(`/channels/${c.id}`, { name: c.name, min_severity: c.min_severity, escalation_only: c.escalation_only, duty: c.duty, enabled: !c.enabled }), onSuccess: refresh })
  const remove = useMutation({
    mutationFn: (c: Channel) => api.delete(`/channels/${c.id}`),
    onSuccess: () => { setDeleting(null); refresh() },
    onError: () => setDeleting(null),
  })
  return (
    <AlertTabs title="Notifications" sub="Where alerts are sent. Failed deliveries retry for several hours.">
      <div className="list-tools">
        {channels.data && channels.data.length > 0 ? <OnCallNow channels={channels.data} /> : <span />}
        <button type="button" className="btn primary" onClick={() => { setError(''); setAdding(true) }}><Plus size={15} aria-hidden="true" /> Add channel</button>
      </div>
      {notice && <div className={test.isError ? 'flash' : 'saved'} role="status" style={{ marginBottom: 10 }}>{notice}</div>}
      {channels.isError && <div className="notice" role="alert">{channels.error.message}</div>}
      {channels.data && (
        <ul className="slist" aria-label="Notification channels">
          {channels.data.length === 0 && <li className="slist-empty">No channels. Alerts show in {brandName()} but aren't sent anywhere. Add email, Telegram or another channel to be told.</li>}
          {channels.data.map(c => (
            <li key={c.id} className={c.enabled ? 'slist-row' : 'slist-row off'} onClick={() => setEditing(c)}>
              <div><span className="slist-name">{c.name}</span><span className="slist-sub">{KINDS[c.kind]} to {c.target}</span></div>
              <div className="slist-facts" title={describeDuty(c.duty)}>{c.escalation_only ? 'Unacknowledged alerts' : `${LABEL[c.min_severity]} and worse`}{c.duty ? `, ${c.on_duty_now ? 'on call now' : 'off duty now'}` : ''}</div>
              <div className="slist-flags">
                {!c.enabled && <span className="flag off">Off</span>}
                {c.enabled && c.last_error && <span className="flag warn" title={c.last_error}>Failing</span>}
              </div>
              <div className="slist-side">
                <span className="slist-when" title="Last sent">{c.last_sent_at ? ago(c.last_sent_at) : 'Nothing sent yet'}</span>
                <button type="button" className="btn small" onClick={e => { e.stopPropagation(); setEditing(c) }}>Edit</button>
              </div>
            </li>
          ))}
        </ul>
      )}
        <Drawer wide open={adding} onClose={() => setAdding(false)} onSubmit={() => { setError(''); create.mutate() }} title="Add channel"
          sub="Where alerts are sent. Failed deliveries retry for several hours."
          footer={<><button className="btn primary" disabled={create.isPending}>Add channel</button><button type="button" className="btn" onClick={() => setAdding(false)}>Cancel</button></>}>
            {error && <div className="flash" role="alert">{error}</div>}
            <div className="row even">
              <label className="field">Type
                <select className="input" value={kind} onChange={e => setKind(e.target.value as Channel['kind'])}>
                  {Object.entries(KINDS).map(([k, text]) => <option key={k} value={k}>{text}</option>)}
                </select>
              </label>
              <label className="field">Name<input className="input" required maxLength={128} value={name} onChange={e => setName(e.target.value)} /></label>
            </div>
            {kind === 'push' && <p className="hint">Goes to the installed app, or the browser, of everyone here who turned notifications on under Your account. People limited to certain devices only hear about those. The text is the alert's own, so there is no template.</p>}
            {kind === 'email' && (
              <>
                <div className="row">
                  <label className="field">Mail server<input className="input" required spellCheck={false} placeholder="smtp.example.com" value={smtpHost} onChange={e => setSmtpHost(e.target.value)} /></label>
                  <label className="field">Port<input className="input" required type="number" min={1} max={65535} value={smtpPort} onChange={e => setSmtpPort(e.target.value)} /></label>
                </div>
                <div className="row even">
                  <label className="field">Mail username<input className="input" autoComplete="off" spellCheck={false} value={username} onChange={e => setUsername(e.target.value)} placeholder="Optional" /></label>
                  <label className="field">Mail password<input className="input" type="password" autoComplete="new-password" value={password} onChange={e => setPassword(e.target.value)} /></label>
                </div>
                <div className="row even">
                  <label className="field">From<input className="input" required type="email" value={from} onChange={e => setFrom(e.target.value)} /></label>
                  <label className="field">To <span className="hint">Separate several with commas.</span><input className="input" required value={to} onChange={e => setTo(e.target.value)} /></label>
                </div>
              </>
            )}
            {JSON_SETTINGS[kind] && <label className="field">Settings <span className="hint">{JSON_SETTINGS[kind]}</span><textarea className="input" required rows={4} spellCheck={false} autoComplete="off" value={jsonSettings} onChange={e => setJsonSettings(e.target.value)} /></label>}
            {kind === 'pagerduty' && <label className="field">Routing key<input className="input" required type="password" autoComplete="off" value={botToken} onChange={e => setBotToken(e.target.value)} /></label>}
            {(kind === 'webhook' || kind === 'slack' || kind === 'ntfy') && <label className="field">Webhook URL<input className="input" required type="url" spellCheck={false} placeholder="https://" value={url} onChange={e => setUrl(e.target.value)} /></label>}
            {kind === 'webhook' && <label className="field">Signing secret <span className="hint">Optional. Signs each request in the X-NOCOne-Signature header.</span><input className="input" type="password" autoComplete="new-password" value={signing} onChange={e => setSigning(e.target.value)} /></label>}
            {kind === 'telegram' && (
              <div className="row even">
                <label className="field">Bot token<input className="input" required type="password" autoComplete="off" value={botToken} onChange={e => setBotToken(e.target.value)} /></label>
                <label className="field">Chat ID<input className="input" required spellCheck={false} value={chatId} onChange={e => setChatId(e.target.value)} /></label>
              </div>
            )}
            {kind !== 'webhook' && kind !== 'push' && <TemplateEditor value={template} onChange={setTemplate} />}
            <label className="field">Send alerts of at least
              <select className="input" value={minSeverity} onChange={e => setMinSeverity(e.target.value as Channel['min_severity'])}>
                {Object.entries(LABEL).map(([k, text]) => <option key={k} value={k}>{text}</option>)}
              </select>
            </label>
            <label className="check"><input type="checkbox" checked={escalationOnly} onChange={e => setEscalationOnly(e.target.checked)} /> Only alerts nobody acknowledged in time</label>
            <DutyEditor value={duty} onChange={setDuty} />
        </Drawer>
      {editing && <ChannelDialog channel={editing} onClose={() => { setEditing(null); refresh() }} testing={test.isPending}
        onTest={() => { setNotice(''); test.mutate(editing) }} onToggle={() => { toggle.mutate(editing); setEditing(null) }} onDelete={() => { setDeleting(editing); setEditing(null) }} />}
      {channels.data && <EscalationPolicies channels={channels.data} />}
      <Confirm open={!!deleting} title={`Delete ${deleting?.name}?`} body="Alerts stop being sent here, and anything queued for it is dropped." confirm="Delete channel" busy={remove.isPending} onConfirm={() => deleting && remove.mutate(deleting)} onCancel={() => setDeleting(null)} />
    </AlertTabs>
  )
}

