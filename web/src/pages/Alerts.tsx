import { conditionText } from './AlertCheckers'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { useEffect, useRef, useState, type FormEvent, type ReactNode } from 'react'
import { Link, NavLink, useLocation } from 'react-router-dom'
import { Card, Confirm, Status, usePageTitle } from '../components/ui'
import { api } from '../lib/api'
import { ago, count } from '../lib/format'
import type { Alert, AlertRule, Channel, RuleKind } from '../lib/types'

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
}
const usesPattern = (kind: RuleKind) => kind === 'syslog_match' || kind === 'trap_match'
const usesThreshold = (kind: RuleKind) => kind === 'device_cpu' || kind === 'port_use' || kind === 'port_anomaly'

function waitText(seconds: number) {
  if (seconds === 0) return 'Immediately'
  if (seconds < 120) return `After ${seconds} s`
  return `After ${Math.round(seconds / 60)} min`
}

export function AlertTable({ alerts, canAck, hideDevice }: { alerts: Alert[]; canAck: boolean; hideDevice?: boolean }) {
  const queryClient = useQueryClient()
  const ack = useMutation({
    mutationFn: (id: string) => api.post(`/alerts/${id}/ack`),
    onSettled: () => {
      queryClient.invalidateQueries({ queryKey: ['alerts'] })
      queryClient.invalidateQueries({ queryKey: ['device-alerts'] })
    },
  })
  const silence = useMutation({
    mutationFn: ({ id, choice }: { id: string; choice: string }) => api.post(`/alerts/${id}/ignore`, choice === 'ok' ? { until_ok: true } : choice === 'off' ? {} : { until: new Date(Date.now() + Number(choice) * 3_600_000).toISOString() }),
    onSettled: () => {
      queryClient.invalidateQueries({ queryKey: ['alerts'] })
      queryClient.invalidateQueries({ queryKey: ['device-alerts'] })
    },
  })
  const isSilenced = (a: Alert) => a.ignored_until_ok || (a.ignored_until != null && new Date(a.ignored_until) > new Date())
  return (
    <div className="tbl">
      {silence.isError && <div className="flash" role="alert" style={{ marginBottom: 10 }}>{silence.error.message}</div>}
      {ack.isError && <div className="flash" role="alert" style={{ marginBottom: 10 }}>{ack.error.message}</div>}
      <table>
        <thead><tr><th>Severity</th>{!hideDevice && <th>Device</th>}<th>Problem</th><th>Rule</th><th className="num">For</th><th /></tr></thead>
        <tbody>
          {alerts.map(a => (
            <tr key={a.id}>
              <td><Status kind={a.severity}>{LABEL[a.severity]}</Status></td>
              {!hideDevice && <td className="nw">{a.device_id ? <Link to={`/devices/${a.device_id}`}>{a.device_name}</Link> : a.device_name}</td>}
              <td>{a.message}</td>
              <td className="dim nw">{a.rule_name}</td>
              <td className="num nw" title={new Date(a.started_at).toLocaleString()}>{ago(a.started_at).replace(' ago', '')}</td>
              <td className="num nw">
                {a.acked_at
                  ? <span className="dim">Acknowledged by {a.acked_by}</span>
                  : canAck && <button className="btn small" disabled={ack.isPending} onClick={() => ack.mutate(a.id)}>Acknowledge</button>}
                {canAck && (
                  <select className="btn small silence" aria-label={`Silence notifications about ${a.message}`} value="" disabled={silence.isPending} onChange={e => e.target.value && silence.mutate({ id: a.id, choice: e.target.value })}>
                    <option value="">{isSilenced(a) ? (a.ignored_until_ok ? 'Silenced until it clears' : 'Silenced for now') : 'Silence…'}</option>
                    {isSilenced(a) ? <option value="off">Notify again</option> : <><option value="ok">Until it clears</option><option value="1">1 hour</option><option value="4">4 hours</option><option value="24">24 hours</option></>}
                  </select>
                )}
              </td>
            </tr>
          ))}
        </tbody>
      </table>
    </div>
  )
}

function AlertTabs({ children, title, sub, isAdmin }: { children: ReactNode; title: string; sub: string; isAdmin?: boolean }) {
  const inSettings = useLocation().pathname.startsWith('/settings')
  return (
    <>
      <div className="head"><h1>{title}<span className="sub">{sub}</span></h1></div>
      {!inSettings && (
        <nav className="tabs" aria-label="Alert sections">
          <NavLink to="/alerts" end>Alerts</NavLink>
          <NavLink to="/alerts/rules">Rules</NavLink>
          {isAdmin !== false && <NavLink to="/settings/notifications">Notifications</NavLink>}
        </nav>
      )}
      {children}
    </>
  )
}

export function Alerts({ canWrite }: { canWrite: boolean }) {
  usePageTitle('Alerts')
  const firing = useQuery({ queryKey: ['alerts'], queryFn: () => api.get<Alert[]>('/alerts'), refetchInterval: 15_000 })
  const history = useQuery({ queryKey: ['alerts-history'], queryFn: () => api.get<Alert[]>('/alerts/history'), refetchInterval: 60_000 })
  const me = useQuery<{ role: string } | null>({ queryKey: ['me'], enabled: false })
  return (
    <AlertTabs title="Alerts" sub="What needs attention now, and what recently recovered." isAdmin={me.data?.role === 'admin'}>
      <div className="grid">
        <Card className="s12" title="Active" note={firing.data ? count(firing.data.length) : undefined}>
          {firing.isError && <div className="notice" role="alert">{firing.error.message}</div>}
          {firing.data?.length === 0 && <p className="dim">Nothing needs attention.</p>}
          {!!firing.data?.length && <AlertTable alerts={firing.data} canAck={canWrite} />}
        </Card>
        <Card className="s12" title="Recently resolved">
          {history.data?.length === 0 && <p className="dim">No alerts have resolved yet.</p>}
          {!!history.data?.length && (
            <div className="tbl">
              <table>
                <thead><tr><th>Severity</th><th>Device</th><th>Problem</th><th>Rule</th><th className="num">Resolved</th></tr></thead>
                <tbody>
                  {history.data.map(a => (
                    <tr key={a.id}>
                      <td><Status kind={a.severity}>{LABEL[a.severity]}</Status></td>
                      <td className="nw">{a.device_id ? <Link to={`/devices/${a.device_id}`}>{a.device_name}</Link> : a.device_name}</td>
                      <td>{a.message}</td>
                      <td className="dim nw">{a.rule_name}</td>
                      <td className="num nw">{ago(a.resolved_at)}</td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          )}
        </Card>
      </div>
    </AlertTabs>
  )
}

function RuleForm({ rule, onDone }: { rule?: AlertRule; onDone: () => void }) {
  const queryClient = useQueryClient()
  const [name, setName] = useState(rule?.name ?? '')
  const [kind, setKind] = useState<RuleKind>(rule?.kind ?? 'port_use')
  const [threshold, setThreshold] = useState(String(rule?.threshold ?? 80))
  const [wait, setWait] = useState(String(rule?.for_seconds ?? 300))
  const [severity, setSeverity] = useState<AlertRule['severity']>(rule?.severity ?? 'warning')
  const [escalate, setEscalate] = useState(String(rule?.escalate_after_s ?? 0))
  const [pattern, setPattern] = useState(rule?.pattern ?? '')
  const [preview, setPreview] = useState<string[] | null>(null)
  const body = () => ({ name: name || 'Preview', kind, threshold: usesThreshold(kind) ? Number(threshold) : null, for_seconds: Number(wait), severity, enabled: rule?.enabled ?? true, escalate_after_s: Number(escalate), pattern: usesPattern(kind) ? pattern : '' })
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
        <label className="field">Alert when
          <select className="input" value={kind} onChange={e => setKind(e.target.value as RuleKind)}>
            {Object.entries(KIND).filter(([k]) => k !== 'checker').map(([k, text]) => <option key={k} value={k}>{text}</option>)}
          </select>
        </label>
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
      <label className="field">Escalate if not acknowledged after (s) <span className="hint">0 is off. Otherwise it repeats at this interval, and also reaches escalation-only channels.</span>
        <input className="input" required type="number" min={0} max={604800} value={escalate} onChange={e => setEscalate(e.target.value)} />
      </label>
      {preview && (
        <div className="saved" role="status">
          {preview.length === 0 ? 'Nothing matches this rule right now.' : <>Right now this would catch {preview.length}:<ul style={{ margin: '6px 0 0', paddingLeft: 18 }}>{preview.slice(0, 10).map(m => <li key={m}>{m}</li>)}</ul></>}
        </div>
      )}
      <div className="form-actions">
        <button className="btn primary" disabled={save.isPending}>{rule ? 'Save rule' : 'Add rule'}</button>
        <button type="button" className="btn" disabled={runPreview.isPending} onClick={() => runPreview.mutate()}>Preview</button>
        {rule && <button type="button" className="btn" onClick={onDone}>Cancel</button>}
      </div>
    </form>
  )
}

export function AlertRules({ canWrite, isAdmin }: { canWrite: boolean; isAdmin: boolean }) {
  usePageTitle('Alert rules')
  const queryClient = useQueryClient()
  const rules = useQuery({ queryKey: ['alert-rules'], queryFn: () => api.get<AlertRule[]>('/alert-rules'), refetchInterval: 30_000 })
  const [editing, setEditing] = useState<AlertRule | null>(null)
  const [deleting, setDeleting] = useState<AlertRule | null>(null)
  const refresh = () => queryClient.invalidateQueries({ queryKey: ['alert-rules'] })
  const toggle = useMutation({
    mutationFn: (r: AlertRule) => api.patch(`/alert-rules/${r.id}`, { ...r, enabled: !r.enabled }),
    onSuccess: refresh,
  })
  const remove = useMutation({
    mutationFn: (r: AlertRule) => api.delete(`/alert-rules/${r.id}`),
    onSuccess: () => { setDeleting(null); refresh() },
    onError: () => setDeleting(null),
  })
  return (
    <AlertTabs title="Alerts" sub="Rules decide what counts as a problem." isAdmin={isAdmin}>
      {canWrite && <div className="form-actions" style={{ marginBottom: 12 }}><Link className="btn primary" to="/alerts/checkers/new">New checker</Link><span className="dim">Alert on any value of any device, port, sensor or other item.</span></div>}
      <div className="grid">
        <section className="card s12">
          {(toggle.isError || remove.isError) && <div className="flash" role="alert" style={{ marginBottom: 10 }}>{(toggle.error ?? remove.error)?.message}</div>}
          {rules.isPending && <p role="status">Loading…</p>}
          {rules.isError && <div className="notice" role="alert">{rules.error.message}</div>}
          {rules.data?.length === 0 && <p className="dim">No rules yet. New problems won't raise alerts until you add one.</p>}
          {!!rules.data?.length && (
            <div className="tbl">
              <table>
                <thead><tr><th>Name</th><th>Condition</th><th>Wait</th><th>Severity</th><th>Status</th><th className="num">Active</th>{canWrite && <th />}</tr></thead>
                <tbody>
                  {rules.data.map(r => (
                    <tr key={r.id} className={r.enabled ? '' : 'muted-row'}>
                      <td className="nw">{r.kind === 'checker' ? <Link to={`/alerts/checkers/${r.id}`}><strong>{r.name}</strong></Link> : <strong>{r.name}</strong>}</td>
                      <td>{r.kind === 'checker' ? <><span className="addr-type">{r.entity_type}</span> <span className="mono checker-values">{conditionText(r.conditions, r.match_all)}</span></> : <>{KIND[r.kind]}{usesThreshold(r.kind) && ` ${r.threshold}%`}</>}</td>
                      <td className="nw">{waitText(r.for_seconds)}</td>
                      <td><Status kind={r.severity}>{LABEL[r.severity]}</Status></td>
                      <td>{r.enabled ? <Status kind="good">On</Status> : <Status kind="off">Off</Status>}</td>
                      <td className="num">{count(r.open_alerts)}</td>
                      {canWrite && (
                        <td className="table-actions"><div className="actions">
                          {r.kind === 'checker' ? <Link className="btn small" to={`/alerts/checkers/${r.id}/edit`}>Edit</Link> : <button className="btn small" onClick={() => setEditing(r)}>Edit</button>}
                          <button className="btn small" disabled={toggle.isPending} onClick={() => toggle.mutate(r)}>{r.enabled ? 'Turn off' : 'Turn on'}</button>
                          <button className="btn small danger" onClick={() => setDeleting(r)}>Delete</button>
                        </div></td>
                      )}
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          )}
        </section>
        {canWrite && (
          <Card className="s12" title={editing ? `Edit ${editing.name}` : 'Add rule'}>
            <RuleForm key={editing?.id ?? 'new'} rule={editing ?? undefined} onDone={() => setEditing(null)} />
          </Card>
        )}
      </div>
      <Confirm open={!!deleting} title={`Delete ${deleting?.name}?`} body="Its active alerts and history are removed too." confirm="Delete rule" busy={remove.isPending} onConfirm={() => deleting && remove.mutate(deleting)} onCancel={() => setDeleting(null)} />
    </AlertTabs>
  )
}

const KINDS = { email: 'Email', webhook: 'Webhook', slack: 'Slack or Teams webhook', telegram: 'Telegram', ntfy: 'ntfy', pagerduty: 'PagerDuty', servicenow: 'ServiceNow', jira: 'Jira', splunk: 'Splunk', kafka: 'Kafka' } as const
// Each of these has several settings, entered together as JSON.
const JSON_SETTINGS: Record<string, string> = {
  servicenow: 'JSON with url, username and password.',
  jira: 'JSON with url, username, password (an API token), project and issue_type.',
  splunk: 'JSON with url and token, the HTTP Event Collector token.',
  kafka: 'JSON with brokers (host:port, separated by commas), topic and use_tls, and username and password for SASL PLAIN.',
}

function ChannelDialog({ channel, onClose }: { channel: Channel; onClose: () => void }) {
  const ref = useRef<HTMLDialogElement>(null)
  const [name, setName] = useState(channel.name)
  const [minSeverity, setMinSeverity] = useState(channel.min_severity)
  const [escalationOnly, setEscalationOnly] = useState(channel.escalation_only)
  const [replace, setReplace] = useState(false)
  const [settings, setSettings] = useState('')
  const [error, setError] = useState('')
  useEffect(() => { ref.current?.showModal() }, [])
  const save = useMutation({
    mutationFn: () => {
      const config = !replace ? undefined : channel.kind === 'telegram' ? { bot_token: settings.split(' ')[0], chat_id: settings.split(' ')[1] ?? '' } : channel.kind === 'email' || JSON_SETTINGS[channel.kind] ? JSON.parse(settings) : channel.kind === 'pagerduty' ? { routing_key: settings } : { url: settings }
      return api.patch(`/channels/${channel.id}`, { name, min_severity: minSeverity, enabled: channel.enabled, escalation_only: escalationOnly, config })
    },
    onSuccess: onClose,
    onError: e => setError(e instanceof SyntaxError ? "Those settings aren't valid JSON." : e.message),
  })
  const help = channel.kind === 'telegram' ? 'Bot token, a space, then the chat ID.' : channel.kind === 'email' ? 'JSON with smtp_host, smtp_port, username, password, from and to.' : channel.kind === 'pagerduty' ? 'The routing key.' : JSON_SETTINGS[channel.kind] ?? 'The full address.'
  return (
    <dialog ref={ref} onCancel={onClose}>
      <h2>Edit {channel.name}</h2>
      <form className="form" onSubmit={e => { e.preventDefault(); setError(''); save.mutate() }}>
        {error && <div className="flash" role="alert">{error}</div>}
        <label className="field">Name<input className="input" required maxLength={128} value={name} onChange={e => setName(e.target.value)} /></label>
        <label className="field">Send alerts of at least
          <select className="input" value={minSeverity} onChange={e => setMinSeverity(e.target.value as Channel['min_severity'])}>
            {Object.entries(LABEL).map(([k, text]) => <option key={k} value={k}>{text}</option>)}
          </select>
        </label>
        <label className="check"><input type="checkbox" checked={escalationOnly} onChange={e => setEscalationOnly(e.target.checked)} /> Escalations only</label>
        <label className="check"><input type="checkbox" checked={replace} onChange={e => setReplace(e.target.checked)} /> Replace connection settings <span className="hint">Stored ones are kept otherwise, and never shown.</span></label>
        {replace && <label className="field">New settings <span className="hint">{help}</span><input className="input" type="password" required autoComplete="off" value={settings} onChange={e => setSettings(e.target.value)} /></label>}
        <div className="form-actions">
          <button className="btn primary" disabled={save.isPending}>Save</button>
          <button type="button" className="btn" onClick={onClose}>Cancel</button>
        </div>
      </form>
    </dialog>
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
  const [template, setTemplate] = useState('')
  const [editing, setEditing] = useState<Channel | null>(null)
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
      const config = JSON_SETTINGS[kind] ? JSON.parse(jsonSettings) : kind === 'email'
        ? { smtp_host: smtpHost, smtp_port: Number(smtpPort), username, password, from, to }
        : kind === 'telegram' ? { bot_token: botToken, chat_id: chatId }
        : kind === 'pagerduty' ? { routing_key: botToken }
        : { url, secret: kind === 'webhook' ? signing : '' }
      return api.post('/channels', { name, kind, min_severity: minSeverity, escalation_only: escalationOnly, config: { ...config, template } })
    },
    onSuccess: () => {
      setName(''); setUrl(''); setSigning(''); setBotToken(''); setChatId(''); setPassword(''); setJsonSettings(''); setError('')
      refresh()
    },
    onError: e => setError(e instanceof SyntaxError ? "Those settings aren't valid JSON." : e.message),
  })
  const test = useMutation({
    mutationFn: (c: Channel) => api.post(`/channels/${c.id}/test`),
    onSuccess: (_d, c) => { setNotice(`Test sent to ${c.name}.`); refresh() },
    onError: e => { setNotice(e.message); refresh() },
  })
  const toggle = useMutation({ mutationFn: (c: Channel) => api.patch(`/channels/${c.id}`, { name: c.name, min_severity: c.min_severity, escalation_only: c.escalation_only, enabled: !c.enabled }), onSuccess: refresh })
  const remove = useMutation({
    mutationFn: (c: Channel) => api.delete(`/channels/${c.id}`),
    onSuccess: () => { setDeleting(null); refresh() },
    onError: () => setDeleting(null),
  })
  return (
    <AlertTabs title="Notifications" sub="Where alerts are sent. Failed deliveries retry for several hours.">
      <div className="grid">
        <section className="card s12">
          {notice && <div className={test.isError ? 'flash' : 'saved'} role="status" style={{ marginBottom: 10 }}>{notice}</div>}
          {channels.isPending && <p role="status">Loading…</p>}
          {channels.isError && <div className="notice" role="alert">{channels.error.message}</div>}
          {channels.data?.length === 0 && <p className="dim">No notification channels yet. Alerts appear in NOCOne but aren't sent anywhere.</p>}
          {!!channels.data?.length && (
            <div className="tbl">
              <table>
                <thead><tr><th>Name</th><th>Type</th><th>Sends to</th><th>Minimum</th><th>Status</th><th>Last sent</th><th /></tr></thead>
                <tbody>
                  {channels.data.map(c => (
                    <tr key={c.id} className={c.enabled ? '' : 'muted-row'}>
                      <td className="nw"><strong>{c.name}</strong>{c.escalation_only && <span className="dim"> · escalations only</span>}</td>
                      <td className="nw">{KINDS[c.kind]}</td>
                      <td className="dim">{c.target}</td>
                      <td><Status kind={c.min_severity}>{LABEL[c.min_severity]}</Status></td>
                      <td>{!c.enabled ? <Status kind="off">Off</Status> : c.last_error ? <span title={c.last_error}><Status kind="serious">Failing</Status></span> : <Status kind="good">On</Status>}</td>
                      <td className="nw">{c.last_error ? <span className="dim">{c.last_error}</span> : ago(c.last_sent_at)}</td>
                      <td className="table-actions"><div className="actions">
                        <button className="btn small" disabled={test.isPending} onClick={() => { setNotice(''); test.mutate(c) }}>Send test</button>
                        <button className="btn small" onClick={() => setEditing(c)}>Edit</button>
                        <button className="btn small" onClick={() => toggle.mutate(c)}>{c.enabled ? 'Turn off' : 'Turn on'}</button>
                        <button className="btn small danger" onClick={() => setDeleting(c)}>Delete</button>
                      </div></td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          )}
        </section>
        <Card className="s12" title="Add channel">
          <form className="form" onSubmit={e => { e.preventDefault(); setError(''); create.mutate() }}>
            {error && <div className="flash" role="alert">{error}</div>}
            <div className="row even">
              <label className="field">Type
                <select className="input" value={kind} onChange={e => setKind(e.target.value as Channel['kind'])}>
                  {Object.entries(KINDS).map(([k, text]) => <option key={k} value={k}>{text}</option>)}
                </select>
              </label>
              <label className="field">Name<input className="input" required maxLength={128} value={name} onChange={e => setName(e.target.value)} /></label>
            </div>
            {kind === 'email' && (
              <>
                <div className="row">
                  <label className="field">Mail server<input className="input" required spellCheck={false} placeholder="smtp.example.com" value={smtpHost} onChange={e => setSmtpHost(e.target.value)} /></label>
                  <label className="field">Port<input className="input" required type="number" min={1} max={65535} value={smtpPort} onChange={e => setSmtpPort(e.target.value)} /></label>
                </div>
                <div className="row even">
                  <label className="field">Mail username <span className="hint">Optional.</span><input className="input" autoComplete="off" spellCheck={false} value={username} onChange={e => setUsername(e.target.value)} /></label>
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
            {kind !== 'webhook' && <label className="field">Message template <span className="hint">Optional. For example: [{'{{'}.Severity{'}}'}] {'{{'}.Device{'}}'}: {'{{'}.Text{'}}'}</span><input className="input" spellCheck={false} maxLength={2000} value={template} onChange={e => setTemplate(e.target.value)} /></label>}
            <label className="field">Send alerts of at least
              <select className="input" value={minSeverity} onChange={e => setMinSeverity(e.target.value as Channel['min_severity'])}>
                {Object.entries(LABEL).map(([k, text]) => <option key={k} value={k}>{text}</option>)}
              </select>
            </label>
            <label className="check"><input type="checkbox" checked={escalationOnly} onChange={e => setEscalationOnly(e.target.checked)} /> Escalations only <span className="hint">Only hears about alerts nobody acknowledged in time.</span></label>
            <div className="form-actions"><button className="btn primary" disabled={create.isPending}>Add channel</button></div>
          </form>
        </Card>
      </div>
      {editing && <ChannelDialog channel={editing} onClose={() => { setEditing(null); refresh() }} />}
      <Confirm open={!!deleting} title={`Delete ${deleting?.name}?`} body="Alerts stop being sent here, and anything queued for it is dropped." confirm="Delete channel" busy={remove.isPending} onConfirm={() => deleting && remove.mutate(deleting)} onCancel={() => setDeleting(null)} />
    </AlertTabs>
  )
}
