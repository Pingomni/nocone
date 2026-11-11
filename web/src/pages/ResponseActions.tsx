import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Plus } from 'lucide-react'
import { useState } from 'react'
import { Link } from 'react-router-dom'
import { Confirm, Status } from '../components/ui'
import { Drawer, DrawerDanger } from '../components/Drawer'
import { AlertTabs } from './Alerts'
import { api } from '../lib/api'
import { brandName } from '../lib/brand'
import { ago } from '../lib/format'
import type { AlertRule } from '../lib/types'

interface ActionConfig { method: string; url: string; headers: Record<string, string>; body: string; secret: string }
interface Action {
  id: string
  name: string
  enabled: boolean
  on_event: 'firing' | 'resolved'
  rule_ids: string[]
  mode: 'auto' | 'approval'
  max_per_hour: number
  target: string
  created_by: string
  config?: ActionConfig
}
interface Run {
  id: string
  action: string
  alert_id: string
  event: string
  summary: string
  state: 'awaiting' | 'queued' | 'running' | 'done' | 'failed' | 'rejected' | 'expired' | 'skipped'
  detail: string
  status_code: number | null
  requested_at: string
  decided_by: string
  ran_at: string | null
}

const STATE: Record<Run['state'], { kind: 'good' | 'warning' | 'serious' | 'critical' | 'off'; label: string }> = {
  awaiting: { kind: 'warning', label: 'Waiting for approval' },
  queued: { kind: 'off', label: 'About to run' },
  running: { kind: 'off', label: 'Running' },
  done: { kind: 'good', label: 'Done' },
  failed: { kind: 'critical', label: 'Failed' },
  rejected: { kind: 'off', label: 'Rejected' },
  expired: { kind: 'off', label: 'Expired' },
  skipped: { kind: 'serious', label: 'Skipped' },
}

// Headers are typed one a line, as "Name: value".
const headerText = (h: Record<string, string>) => Object.entries(h ?? {}).map(([k, v]) => `${k}: ${v}`).join('\n')
function parseHeaders(text: string) {
  const out: Record<string, string> = {}
  for (const line of text.split('\n')) {
    const at = line.indexOf(':')
    if (at > 0) out[line.slice(0, at).trim()] = line.slice(at + 1).trim()
  }
  return out
}

function ActionEditor({ action, rules, onClose }: { action: Action | null; rules: AlertRule[]; onClose: () => void }) {
  const queryClient = useQueryClient()
  const [name, setName] = useState(action?.name ?? '')
  const [onEvent, setOnEvent] = useState<Action['on_event']>(action?.on_event ?? 'firing')
  const [mode, setMode] = useState<Action['mode']>(action?.mode ?? 'approval')
  const [chosen, setChosen] = useState<string[]>(action?.rule_ids ?? [])
  const [perHour, setPerHour] = useState(String(action?.max_per_hour ?? 10))
  const [method, setMethod] = useState(action?.config?.method ?? 'POST')
  const [url, setUrl] = useState(action?.config?.url ?? '')
  const [headers, setHeaders] = useState(headerText(action?.config?.headers ?? {}))
  const [body, setBody] = useState(action?.config?.body ?? '')
  const [secret, setSecret] = useState('')
  const [deleting, setDeleting] = useState(false)
  const config = () => ({ method, url, headers: parseHeaders(headers), body, secret })
  const refresh = () => queryClient.invalidateQueries({ queryKey: ['response-actions'] })
  const save = useMutation({
    mutationFn: () => {
      const data = { name, enabled: action?.enabled ?? true, on_event: onEvent, mode, rule_ids: chosen, max_per_hour: Number(perHour), config: config() }
      return action ? api.put(`/response-actions/${action.id}`, data) : api.post('/response-actions', data)
    },
    onSuccess: () => { refresh(); onClose() },
  })
  const test = useMutation({ mutationFn: () => api.post<{ message: string }>('/response-actions/test', { id: action?.id ?? '', config: config() }) })
  const remove = useMutation({ mutationFn: () => api.delete(`/response-actions/${action?.id}`), onSuccess: () => { refresh(); onClose() } })
  return (
    <Drawer wide open onClose={onClose} onSubmit={() => save.mutate()} title={action ? action.name : 'Add response action'}
      sub="A request sent to another system, such as an automation tool or a router's API, when an alert fires or clears."
      footer={<><button className="btn primary" disabled={save.isPending}>{action ? 'Save changes' : 'Add action'}</button><button type="button" className="btn" disabled={test.isPending || !url} onClick={() => test.mutate()}>{test.isPending ? 'Sending…' : 'Send a test'}</button><button type="button" className="btn" onClick={onClose}>Cancel</button></>}>
      {save.isError && <div className="flash" role="alert">{save.error.message}</div>}
      {test.isError && <div className="flash" role="alert">{test.error.message}</div>}
      {test.isSuccess && <div className="saved" role="status">{test.data.message} It was sent with a made-up alert.</div>}
      <label className="field">Name<input className="input" required autoFocus maxLength={128} value={name} onChange={e => setName(e.target.value)} placeholder="Run the isolate playbook" /></label>
      <fieldset className="rule-action">
        <legend>How it runs</legend>
        <label className={mode === 'approval' ? 'rule-choice on' : 'rule-choice'}>
          <input type="radio" name="action-mode" checked={mode === 'approval'} onChange={() => setMode('approval')} />
          <span className="rule-choice-title">After someone approves it</span>
          <span className="rule-choice-text">It waits on this page for up to a day. Best for anything that changes the network.</span>
        </label>
        <label className={mode === 'auto' ? 'rule-choice on' : 'rule-choice'}>
          <input type="radio" name="action-mode" checked={mode === 'auto'} onChange={() => setMode('auto')} />
          <span className="rule-choice-title">By itself</span>
          <span className="rule-choice-text">At once, with nobody asked. Best for opening tickets or collecting diagnostics.</span>
        </label>
      </fieldset>
      <div className="row even">
        <label className="field">When<select className="input" value={onEvent} onChange={e => setOnEvent(e.target.value as Action['on_event'])}>
          <option value="firing">An alert fires</option>
          <option value="resolved">An alert clears</option>
        </select></label>
        <label className="field">At most this many runs an hour <span className="hint">More are skipped.</span><input className="input" required type="number" min={1} max={1000} value={perHour} onChange={e => setPerHour(e.target.value)} /></label>
      </div>
      <fieldset className="drawer-checks">
        <legend>For alerts of these rules</legend>
        {rules.map(r => (
          <label className="check" key={r.id}><input type="checkbox" checked={chosen.includes(r.id)} onChange={e => setChosen(e.target.checked ? [...chosen, r.id] : chosen.filter(x => x !== r.id))} /> {r.name}</label>
        ))}
      </fieldset>
      <div className="row">
        <label className="field" style={{ maxWidth: 130 }}>Method<select className="input" value={method} onChange={e => setMethod(e.target.value)}>
          {['POST', 'PUT', 'PATCH', 'DELETE', 'GET'].map(m => <option key={m}>{m}</option>)}
        </select></label>
        <label className="field" style={{ flex: 1 }}>URL<input className="input mono" required spellCheck={false} maxLength={1000} value={url} onChange={e => setUrl(e.target.value)} placeholder="https://automation.example.com/api/jobs/42/launch" /></label>
      </div>
      <p className="hint">Details of the alert can go in the path and the body, never the host: <span className="mono">{'{{urlpath .Host}}'}</span> in a URL, <span className="mono">{'{{json .Device}}'}</span> in a body. The details are .Device, .Host, .Text, .Severity, .Rule, .Location, .Event, .AlertID and .Fields.</p>
      <label className="field">Headers <span className="hint">One a line, such as Authorization: Bearer … They are stored encrypted.</span>
        <textarea className="input mono" rows={3} spellCheck={false} value={headers} onChange={e => setHeaders(e.target.value)} placeholder="Authorization: Bearer …" /></label>
      {method !== 'GET' && (
        <label className="field">Body <span className="hint">Leave empty to send the alert as JSON, as a webhook channel does.</span>
          <textarea className="input mono" rows={5} spellCheck={false} maxLength={8000} value={body} onChange={e => setBody(e.target.value)} placeholder={'{"extra_vars": {"target": {{json .Host}}}}'} /></label>
      )}
      <label className="field">Signing secret <span className="hint">Optional. Signs the body in the X-NOCOne-Signature header.{action ? ' Leave empty to keep the one saved.' : ''}</span>
        <input className="input" type="password" autoComplete="new-password" value={secret} onChange={e => setSecret(e.target.value)} /></label>
      {action && <DrawerDanger><button type="button" className="btn danger" onClick={() => setDeleting(true)}>Delete action</button></DrawerDanger>}
      <Confirm open={deleting} title={`Delete ${action?.name}?`} body="It stops running, and its history is removed." confirm="Delete action" busy={remove.isPending} onConfirm={() => remove.mutate()} onCancel={() => setDeleting(false)} />
    </Drawer>
  )
}

export function ResponseActions({ canManage }: { canManage: boolean }) {
  const queryClient = useQueryClient()
  const actions = useQuery({ queryKey: ['response-actions'], queryFn: () => api.get<Action[]>('/response-actions') })
  const runs = useQuery({ queryKey: ['response-action-runs'], queryFn: () => api.get<Run[]>('/response-actions/runs'), refetchInterval: 10_000 })
  const rules = useQuery({ queryKey: ['alert-rules'], queryFn: () => api.get<AlertRule[]>('/alert-rules') })
  const [open, setOpen] = useState<Action | 'new' | null>(null)
  const refreshRuns = () => queryClient.invalidateQueries({ queryKey: ['response-action-runs'] })
  const decide = useMutation({ mutationFn: ({ id, what }: { id: string; what: 'approve' | 'reject' | 'again' }) => api.post(`/response-actions/runs/${id}/${what}`), onSettled: refreshRuns })
  const toggle = useMutation({
    mutationFn: (a: Action) => api.put(`/response-actions/${a.id}`, { name: a.name, enabled: !a.enabled, on_event: a.on_event, mode: a.mode, rule_ids: a.rule_ids, max_per_hour: a.max_per_hour }),
    onSuccess: () => queryClient.invalidateQueries({ queryKey: ['response-actions'] }),
  })
  const ruleName = (id: string) => rules.data?.find(r => r.id === id)?.name ?? 'a deleted rule'
  const waiting = runs.data?.filter(r => r.state === 'awaiting') ?? []
  const past = runs.data?.filter(r => r.state !== 'awaiting') ?? []
  return (
    <AlertTabs title="Response actions" sub={`What ${brandName()} does about an alert, beyond telling people: it calls another system, by itself or once someone approves.`}>
      {decide.isError && <div className="flash" role="alert" style={{ marginBottom: 10 }}>{decide.error.message}</div>}
      {waiting.length > 0 && (
        <section className="actions-waiting" aria-label="Waiting for approval">
          <h2 className="escalation-title">Waiting for approval</h2>
          <ul className="problems">
            {waiting.map(r => (
              <li key={r.id} className="problem warning">
                <div className="problem-head">
                  <Status kind="warning">Waiting</Status>
                  <strong>{r.action}</strong>
                  <button type="button" className="btn small primary" disabled={decide.isPending} onClick={() => decide.mutate({ id: r.id, what: 'approve' })}>Approve and run</button>
                  <button type="button" className="btn small" disabled={decide.isPending} onClick={() => decide.mutate({ id: r.id, what: 'reject' })}>Reject</button>
                </div>
                <p className="problem-meta"><span>For: {r.summary || 'an alert'}</span><span>Asked {ago(r.requested_at)}</span></p>
              </li>
            ))}
          </ul>
        </section>
      )}
      <div className="list-tools">
        <h2 className="escalation-title">Actions</h2>
        {canManage && <button type="button" className="btn primary" onClick={() => setOpen('new')}><Plus size={15} aria-hidden="true" /> Add action</button>}
      </div>
      {actions.isError && <div className="notice" role="alert">{actions.error.message}</div>}
      {actions.data && (
        <ul className="slist" aria-label="Response actions">
          {actions.data.length === 0 && <li className="slist-empty">No actions. Alerts are shown and sent to your <Link to="/alerts/contacts">contacts</Link>, and nothing else happens.</li>}
          {actions.data.map(a => (
            <li key={a.id} className={a.enabled ? 'slist-row' : 'slist-row off'} onClick={() => canManage && setOpen(a)}>
              <div><span className="slist-name">{a.name}</span><span className="slist-sub">{a.target}, when {a.rule_ids.map(ruleName).join(', ')} {a.on_event === 'firing' ? 'fires' : 'clears'}</span></div>
              <div className="slist-facts">{a.mode === 'auto' ? 'Runs by itself' : 'Waits for approval'}, at most {a.max_per_hour} an hour</div>
              <div className="slist-flags">{!a.enabled && <span className="flag off">Off</span>}</div>
              <div className="slist-side">{canManage && <button type="button" className="btn small" disabled={toggle.isPending} onClick={e => { e.stopPropagation(); toggle.mutate(a) }}>{a.enabled ? 'Turn off' : 'Turn on'}</button>}</div>
            </li>
          ))}
        </ul>
      )}
      <h2 className="escalation-title actions-history">What has run</h2>
      {runs.data && (
        <ul className="slist static" aria-label="Runs">
          {past.length === 0 && <li className="slist-empty">Nothing has run yet.</li>}
          {past.map(r => (
            <li key={r.id} className="slist-row">
              <div><span className="slist-name">{r.action}</span><span className="slist-sub">{r.summary || 'An alert'} ({r.event === 'firing' ? 'fired' : 'cleared'})</span></div>
              <div className="slist-facts" title={r.detail}>{r.ran_at ? ago(r.ran_at) : ago(r.requested_at)}{r.decided_by && `, by ${r.decided_by}`}{r.detail && `: ${r.detail.slice(0, 90)}`}</div>
              <div className="slist-flags"><Status kind={STATE[r.state].kind}>{STATE[r.state].label}</Status></div>
              <div className="slist-side">{['done', 'failed', 'skipped', 'expired', 'rejected'].includes(r.state) && r.alert_id && <button type="button" className="btn small" disabled={decide.isPending} onClick={() => decide.mutate({ id: r.id, what: 'again' })}>Run again</button>}</div>
            </li>
          ))}
        </ul>
      )}
      {open && rules.data && <ActionEditor key={open === 'new' ? 'new' : open.id} action={open === 'new' ? null : open} rules={rules.data} onClose={() => setOpen(null)} />}
    </AlertTabs>
  )
}
