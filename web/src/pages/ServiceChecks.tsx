import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Plus } from 'lucide-react'
import { useEffect, useState } from 'react'
import { UPlotChart } from '../charts/UPlotChart'
import { Drawer, DrawerDanger } from '../components/Drawer'
import { Confirm, Status, usePageTitle } from '../components/ui'
import { api } from '../lib/api'
import { ago, count } from '../lib/format'
import type { ServiceCheck, WebCheckInfo } from '../lib/types'

type Kind = ServiceCheck['kind']
const KINDS: Record<Kind, string> = { http: 'Website, with its certificate', tls: 'Certificate only (not a website)', ping: 'Ping', tcp: 'TCP port', dns: 'DNS name' }
const KIND_SHORT: Record<Kind, string> = { http: 'Web', ping: 'Ping', tcp: 'Port', tls: 'Certificate', dns: 'DNS' }
const PLACEHOLDER: Record<Kind, string> = { http: 'https://example.com', ping: '192.0.2.10', tcp: 'example.com:443', tls: 'example.com:443', dns: 'example.com' }

interface History {
  check: ServiceCheck
  uptime: { day: number | null; week: number | null; month: number | null }
  average_ms: number | null
  times: number[]
  latency_ms: (number | null)[]
  outages: { from: string; to: string; runs: number; detail: string; ongoing: boolean }[]
}
interface TestResult { ok: boolean; detail: string; latency_ms: number; cert_expires: string | null; info: WebCheckInfo | null }

const say = (text: string) => window.dispatchEvent(new CustomEvent('nocone:toast', { detail: text }))
const percent = (v: number | null | undefined) => (v == null ? '–' : `${v >= 99.995 ? '100' : v.toFixed(v >= 99 ? 2 : 1)}%`)
const ms = (v: number | null | undefined) => (v == null ? '–' : v >= 1000 ? `${(v / 1000).toFixed(1)} s` : `${v.toFixed(0)} ms`)
const certDays = (c: ServiceCheck, now: number) => (c.cert_expires ? Math.round((new Date(c.cert_expires).getTime() - now) / 86_400_000) : null)

function span(from: string, to: string) {
  const s = Math.max(0, (new Date(to).getTime() - new Date(from).getTime()) / 1000)
  return s < 90 ? `${Math.round(s)} s` : s < 5400 ? `${Math.round(s / 60)} min` : s < 172_800 ? `${(s / 3600).toFixed(1)} h` : `${(s / 86_400).toFixed(1)} days`
}

type Form = Pick<ServiceCheck, 'name' | 'kind' | 'target' | 'interval_s' | 'expect' | 'fail_after' | 'timeout_s' | 'contains' | 'insecure' | 'cert_days' | 'follow_redirects' | 'slow_ms' | 'not_contains' | 'cert_warn_days'>
const BLANK: Form = { name: '', kind: 'http', target: '', interval_s: 60, expect: '', fail_after: 2, timeout_s: 10, contains: '', insecure: false, cert_days: 7, follow_redirects: true, slow_ms: 0, not_contains: '', cert_warn_days: 30 }
const formOf = (c: ServiceCheck): Form => ({ name: c.name, kind: c.kind, target: c.target, interval_s: c.interval_s, expect: c.expect, fail_after: c.fail_after, timeout_s: c.timeout_s, contains: c.contains, insecure: c.insecure, cert_days: c.cert_days, follow_redirects: c.follow_redirects, slow_ms: c.slow_ms, not_contains: c.not_contains, cert_warn_days: c.cert_warn_days })

// What a check tests and when it counts as failing. Used to add one and to change one.
function CheckFields({ form, set }: { form: Form; set: (change: Partial<Form>) => void }) {
  const web = form.kind === 'http', secure = web || form.kind === 'tls'
  const https = web && /^https:/i.test(form.target.trim())
  const n = (text: string) => Number(text) || 0
  return (
    <>
      <label className="field">Type<select className="input" value={form.kind} onChange={e => set({ kind: e.target.value as Kind })}>{Object.entries(KINDS).map(([k, text]) => <option key={k} value={k}>{text}</option>)}</select></label>
      <label className="field">Name<input className="input" required maxLength={128} value={form.name} onChange={e => set({ name: e.target.value })} /></label>
      <label className="field">{form.kind === 'http' ? 'Address' : form.kind === 'dns' ? 'Name to look up' : form.kind === 'ping' ? 'Address or name' : 'Host and port'}<input className="input mono" required spellCheck={false} autoCapitalize="none" placeholder={PLACEHOLDER[form.kind]} value={form.target} onChange={e => set({ target: e.target.value })} /></label>
      {web && <p className="dim check-hint">{https ? 'One check watches the site and its certificate, so you don\'t add the certificate separately.' : 'This address isn\'t https://, so there\'s no certificate to watch.'}</p>}
      {web && (
        <fieldset className="check-group">
          <legend>The answer</legend>
          <label className="check"><input type="checkbox" checked={form.follow_redirects} onChange={e => set({ follow_redirects: e.target.checked })} /> Follow redirects, and judge the page it ends on</label>
          <label className="field">Statuses to accept <span className="hint">Such as 200, or 200, 301, or 2xx. Empty accepts anything below 400.</span><input className="input mono" spellCheck={false} placeholder="Optional" value={form.expect} onChange={e => set({ expect: e.target.value })} /></label>
          <label className="field">Slowest answer allowed (ms) <span className="hint">Slower than this counts as failing. Empty sets no limit.</span><input className="input" type="number" min={0} max={60000} placeholder="No limit" value={form.slow_ms || ''} onChange={e => set({ slow_ms: n(e.target.value) })} /></label>
          <label className="field">Text the page must contain <span className="hint">Catches a page that loads but is the wrong one. Upper and lower case don't matter.</span><input className="input" maxLength={200} placeholder="Optional" value={form.contains} onChange={e => set({ contains: e.target.value })} /></label>
          <label className="field">Text the page must not contain <span className="hint">Such as "error" or "maintenance".</span><input className="input" maxLength={200} placeholder="Optional" value={form.not_contains} onChange={e => set({ not_contains: e.target.value })} /></label>
        </fieldset>
      )}
      {form.kind === 'dns' && <label className="field">Expected address <span className="hint">Empty accepts any answer.</span><input className="input mono" spellCheck={false} placeholder="Optional" value={form.expect} onChange={e => set({ expect: e.target.value })} /></label>}
      {secure && (form.kind === 'tls' || https) && (
        <fieldset className="check-group">
          <legend>The certificate</legend>
          <div className="row even">
            <label className="field">Alert this many days before it ends<input className="input" required type="number" min={1} max={365} value={form.cert_days} onChange={e => set({ cert_days: n(e.target.value) })} /></label>
            <label className="field">Show a warning this many days before<input className="input" required type="number" min={1} max={365} value={form.cert_warn_days} onChange={e => set({ cert_warn_days: n(e.target.value) })} /></label>
          </div>
          <label className="check"><input type="checkbox" checked={form.insecure} onChange={e => set({ insecure: e.target.checked })} /> Accept a private or self-signed certificate <span className="hint">For internal services. Its dates are still checked.</span></label>
        </fieldset>
      )}
      <div className="row even">
        <label className="field">Run every (seconds)<input className="input" required type="number" min={10} max={86400} value={form.interval_s} onChange={e => set({ interval_s: n(e.target.value) })} /></label>
        <label className="field">Give up after (seconds)<input className="input" required type="number" min={1} max={60} value={form.timeout_s} onChange={e => set({ timeout_s: n(e.target.value) })} /></label>
      </div>
      <label className="field">Count it as failing after <span className="hint">More than one stops a single lost answer from raising an alert.</span>
        <select className="input" value={form.fail_after} onChange={e => set({ fail_after: n(e.target.value) })}>{[1, 2, 3, 4, 5, 10].map(v => <option key={v} value={v}>{v === 1 ? 'The first failure' : `${v} failures in a row`}</option>)}</select>
      </label>
    </>
  )
}

function TestLine({ test }: { test: ReturnType<typeof useTest> }) {
  if (test.isPending) return <p className="dim check-test" role="status">Testing…</p>
  if (test.isError) return <div className="flash" role="alert">{test.error.message}</div>
  if (!test.data) return null
  return <div className={`path-callout check-test ${test.data.ok ? 'good' : 'serious'}`} role="status"><Status kind={test.data.ok ? 'good' : 'critical'}>{test.data.ok ? 'Passes' : 'Fails'}</Status><span>{test.data.detail}, in {ms(test.data.latency_ms)}</span></div>
}

const useTest = () => useMutation({ mutationFn: (form: Form) => api.post<TestResult>('/checks/test', form) })

function CheckDrawer({ id, canWrite, onClose }: { id: string; canWrite: boolean; onClose: () => void }) {
  const queryClient = useQueryClient()
  const history = useQuery({ queryKey: ['check', id], queryFn: () => api.get<History>(`/checks/${id}`), refetchInterval: 15_000 })
  const [form, setForm] = useState<Form | null>(null)
  const [deleting, setDeleting] = useState(false)
  const [now] = useState(() => Date.now())
  const refresh = () => { queryClient.invalidateQueries({ queryKey: ['checks'] }); queryClient.invalidateQueries({ queryKey: ['check', id] }) }
  const test = useTest()
  const save = useMutation({ mutationFn: () => api.put(`/checks/${id}`, form), onSuccess: () => { setForm(null); test.reset(); refresh() } })
  const pause = useMutation({ mutationFn: (enabled: boolean) => api.put(`/checks/${id}/enabled`, { enabled }), onSuccess: refresh })
  const run = useMutation({ mutationFn: () => api.post(`/checks/${id}/run`, {}), onSuccess: () => { say('Running it now. The result shows in a few seconds.'); setTimeout(refresh, 4000); setTimeout(refresh, 12_000) }, onError: (e: Error) => say(e.message) })
  const remove = useMutation({ mutationFn: () => api.delete(`/checks/${id}`), onSuccess: () => { queryClient.invalidateQueries({ queryKey: ['checks'] }); onClose() }, onError: () => setDeleting(false) })
  const h = history.data
  const c = h?.check
  const days = c ? certDays(c, now) : null
  const editing = form !== null
  return (
    <Drawer open wide size="large" onClose={onClose} title={c?.name ?? 'Service check'} sub={c ? <>{KIND_SHORT[c.kind]} <span className="mono">{c.target}</span></> : undefined}
      onSubmit={editing ? () => save.mutate() : undefined}
      footer={editing
        ? <><button className="btn primary" disabled={save.isPending}>Save changes</button><button type="button" className="btn" disabled={test.isPending} onClick={() => form && test.mutate(form)}>Test now</button><button type="button" className="btn" onClick={() => { setForm(null); test.reset(); save.reset() }}>Cancel</button></>
        : <><button type="button" className="btn" onClick={onClose}>Close</button>{canWrite && c && <><button type="button" className="btn" onClick={() => setForm(formOf(c))}>Edit</button><button type="button" className="btn" disabled={!c.enabled || run.isPending} onClick={() => run.mutate()}>Run now</button><button type="button" className="btn" disabled={pause.isPending} onClick={() => pause.mutate(!c.enabled)}>{c.enabled ? 'Pause' : 'Resume'}</button></>}</>}>
      {history.isError && <div className="notice" role="alert">{history.error.message}</div>}
      {editing && form && (
        <>
          {save.isError && <div className="flash" role="alert">{save.error.message}</div>}
          <CheckFields form={form} set={change => setForm({ ...form, ...change })} />
          <TestLine test={test} />
        </>
      )}
      {!editing && h && c && (
        <>
          <div className={`check-now ${!c.enabled ? 'paused' : c.status}`}>
            <Status kind={!c.enabled ? 'off' : c.status === 'failed' ? 'critical' : c.status === 'ok' ? 'good' : 'off'}>{!c.enabled ? 'Paused' : c.status === 'failed' ? 'Failing' : c.status === 'ok' ? 'Passing' : 'Waiting for its first run'}</Status>
            <span>{c.enabled && c.detail}{c.enabled && c.status_since && c.status !== 'unknown' ? `, since ${ago(c.status_since)}` : ''}{!c.enabled && 'It doesn\'t run or alert until you resume it.'}</span>
            {c.enabled && c.status === 'ok' && c.fails > 0 && <span className="check-warming">{c.fails} of {c.fail_after} failures in a row</span>}
          </div>
          <dl className="check-figures">
            <div><dt>Last 24 hours</dt><dd>{percent(h.uptime.day)}</dd></div>
            <div><dt>Last 7 days</dt><dd>{percent(h.uptime.week)}</dd></div>
            <div><dt>Last 30 days</dt><dd>{percent(h.uptime.month)}</dd></div>
            <div><dt>Usual response</dt><dd>{ms(h.average_ms)}</dd></div>
            {days != null && <div><dt>Certificate</dt><dd className={days < c.cert_days ? 'bad' : undefined}>{days < 0 ? 'Expired' : `${days} days left`}</dd></div>}
          </dl>
          <WebDetails c={c} now={now} />
          <h3 className="check-sub">Response time, last 24 hours</h3>
          <div className="chart mini"><UPlotChart data={{ times: h.times, series: [{ name: 'Response time', values: h.latency_ms }] }} colors={['--series-1']} fmt={v => ms(v)} label="Response time" compact emptyText="No runs yet. The graph starts after two." /></div>
          <h3 className="check-sub">Outages, last 30 days</h3>
          {h.outages.length === 0 ? <p className="dim">None. Every run in the time kept has passed.</p> : (
            <div className="tbl"><table>
              <thead><tr><th>Started</th><th>Lasted</th><th>Why</th></tr></thead>
              <tbody>{h.outages.map(o => <tr key={o.from}><td className="nw">{new Date(o.from).toLocaleString()}</td><td className="nw">{o.ongoing ? <Status kind="critical">Still failing</Status> : o.runs === 1 ? 'One run' : span(o.from, o.to)}</td><td>{o.detail}</td></tr>)}</tbody>
            </table></div>
          )}
          <dl className="field-list check-settings">
            <div><dt>Runs</dt><dd>Every {c.interval_s} s, giving up after {c.timeout_s} s</dd></div>
            <div><dt>Counts as failing</dt><dd>{c.fail_after === 1 ? 'At the first failure' : `After ${c.fail_after} failures in a row`}</dd></div>
            {c.contains && <div><dt>Must contain</dt><dd>{c.contains}</dd></div>}
            {c.not_contains && <div><dt>Must not contain</dt><dd>{c.not_contains}</dd></div>}
            {c.expect && <div><dt>Accepts</dt><dd className="mono">{c.expect}</dd></div>}
            {c.kind === 'http' && <div><dt>Redirects</dt><dd>{c.follow_redirects ? 'Followed' : 'Not followed'}</dd></div>}
            {c.slow_ms > 0 && <div><dt>Slowest allowed</dt><dd>{ms(c.slow_ms)}</dd></div>}
            {c.info?.cert && <div><dt>Certificate alert</dt><dd>{c.cert_days} days before it ends, with a warning at {c.cert_warn_days}</dd></div>}
            {c.insecure && <div><dt>Certificate</dt><dd>A private one is accepted</dd></div>}
            <div><dt>Last run</dt><dd>{c.last_run_at ? ago(c.last_run_at) : 'Not yet'}</dd></div>
          </dl>
          {canWrite && <DrawerDanger><button type="button" className="btn danger" onClick={() => setDeleting(true)}>Delete this check</button></DrawerDanger>}
        </>
      )}
      <Confirm open={deleting} title={`Delete ${c?.name ?? 'this check'}?`} body="It stops running, and its history is removed." confirm="Delete check" busy={remove.isPending} onConfirm={() => remove.mutate()} onCancel={() => setDeleting(false)} />
    </Drawer>
  )
}

const STEPS = [['lookup_ms', 'Name lookup'], ['connect_ms', 'Connect'], ['tls_ms', 'TLS handshake'], ['wait_ms', 'Waiting for the answer']] as const
const day = (at: string) => new Date(at).toLocaleDateString(undefined, { day: 'numeric', month: 'short', year: 'numeric' })

// What the last run found: what answered and where the time went, then the certificate in full.
function WebDetails({ c, now }: { c: ServiceCheck; now: number }) {
  const info = c.info ?? {}
  const cert = info.cert
  const steps = STEPS.map(([key, label]) => ({ key, label, ms: info[key] ?? 0 })).filter(s => s.ms > 0)
  const total = steps.reduce((sum, s) => sum + s.ms, 0)
  if (!cert && !info.status) return null
  const left = cert ? Math.round((new Date(cert.not_after).getTime() - now) / 86_400_000) : 0
  return (
    <>
      {info.status != null && (
        <>
          <h3 className="check-sub">The last answer</h3>
          <dl className="field-list">
            <div><dt>Status</dt><dd>{info.status}{info.protocol ? `, over ${info.protocol}` : ''}</dd></div>
            {info.final_url && <div><dt>Ended at</dt><dd className="mono">{info.final_url} <span className="dim">after {info.redirects} {info.redirects === 1 ? 'redirect' : 'redirects'}</span></dd></div>}
            {info.address && <div><dt>Answered by</dt><dd className="mono">{info.address}{info.server ? <span className="dim"> {info.server}</span> : null}</dd></div>}
          </dl>
          {total > 0 && (
            <figure className="check-steps" aria-label="Where the time went">
              <div className="check-steps-bar" role="img" aria-label={steps.map(s => `${s.label} ${ms(s.ms)}`).join(', ')}>{steps.map(s => <span key={s.key} className={`step-${s.key}`} style={{ flexGrow: s.ms }} title={`${s.label}: ${ms(s.ms)}`} />)}</div>
              <ul>{steps.map(s => <li key={s.key}><i className={`step-${s.key}`} aria-hidden="true" />{s.label} <b>{ms(s.ms)}</b></li>)}</ul>
            </figure>
          )}
        </>
      )}
      {cert && (
        <>
          <h3 className="check-sub">Certificate</h3>
          {cert.problems.length > 0 && <ul className={`check-problems${c.status === 'failed' ? ' bad' : ''}`}>{cert.problems.map(p => <li key={p}>{p}</li>)}</ul>}
          <dl className="field-list">
            <div><dt>Issued to</dt><dd>{cert.subject}</dd></div>
            <div><dt>Covers</dt><dd className="mono check-names">{cert.names.length ? cert.names.join(', ') : 'No names listed'}</dd></div>
            <div><dt>Issued by</dt><dd>{cert.issuer}{cert.self_signed ? ' (self-signed)' : ''}</dd></div>
            <div><dt>Valid</dt><dd>{day(cert.not_before)} to {day(cert.not_after)}, {left < 0 ? `expired ${-left} days ago` : `${left} days left`}</dd></div>
            {c.cert_changed_at && <div><dt>Replaced</dt><dd>{ago(c.cert_changed_at)}</dd></div>}
            <div><dt>Trusted</dt><dd>{cert.trusted ? 'Yes, by a public authority' : 'No'}{cert.name_matches ? '' : ', and it\'s for another name'}</dd></div>
            <div><dt>Connection</dt><dd>{cert.tls}, {cert.cipher}</dd></div>
            <div><dt>Key</dt><dd>{cert.key}, signed with {cert.signature}</dd></div>
            {cert.chain.length > 0 && <div><dt>Chain</dt><dd>{cert.chain.map(x => `${x.subject} (until ${day(x.not_after)})`).join(', then ')}</dd></div>}
            <div><dt>Fingerprint</dt><dd className="mono check-names">{cert.fingerprint}</dd></div>
          </dl>
        </>
      )}
    </>
  )
}

type Show = 'all' | 'failing' | 'paused'

export function Services({ canWrite }: { canWrite: boolean }) {
  usePageTitle('Service checks')
  const queryClient = useQueryClient()
  const checks = useQuery({ queryKey: ['checks'], queryFn: () => api.get<ServiceCheck[]>('/checks'), refetchInterval: 15_000 })
  const [form, setForm] = useState<Form>(BLANK)
  const [adding, setAdding] = useState(false)
  const [open, setOpen] = useState('')
  const [show, setShow] = useState<Show>('all')
  const [find, setFind] = useState('')
  const [now] = useState(() => Date.now())
  const test = useTest()
  const create = useMutation({
    mutationFn: () => api.post('/checks', form),
    onSuccess: () => { setAdding(false); queryClient.invalidateQueries({ queryKey: ['checks'] }) },
  })
  // A check that was deleted elsewhere closes its panel.
  useEffect(() => { if (open && checks.data && !checks.data.some(c => c.id === open)) setOpen('') }, [open, checks.data])
  const list = checks.data ?? []
  const failing = list.filter(c => c.enabled && c.status === 'failed')
  const paused = list.filter(c => !c.enabled)
  const q = find.trim().toLowerCase()
  const shown = (show === 'failing' ? failing : show === 'paused' ? paused : list).filter(c => !q || c.name.toLowerCase().includes(q) || c.target.toLowerCase().includes(q))
  return (
    <>
      <div className="page-head">
        <div>
          <h1>Service checks</h1>
          <p>Tested from this server: websites, ports, ping, DNS names and certificate expiry. A failing check raises an alert like any device.</p>
        </div>
        {canWrite && <button type="button" className="btn primary" onClick={() => { create.reset(); test.reset(); setForm(BLANK); setAdding(true) }}><Plus size={15} aria-hidden="true" /> Add check</button>}
      </div>
      {checks.isError && <div className="notice" role="alert">{checks.error.message}</div>}
      {list.length > 0 && (
        <div className="check-bar">
          <div className="segmented" role="group" aria-label="Which checks">
            <button type="button" aria-pressed={show === 'all'} onClick={() => setShow('all')}>All <span>{count(list.length)}</span></button>
            <button type="button" aria-pressed={show === 'failing'} onClick={() => setShow('failing')}>Failing <span>{count(failing.length)}</span></button>
            <button type="button" aria-pressed={show === 'paused'} onClick={() => setShow('paused')}>Paused <span>{count(paused.length)}</span></button>
          </div>
          <input className="input compact" type="search" placeholder="Find a check" aria-label="Find a check" value={find} onChange={e => setFind(e.target.value)} />
        </div>
      )}
      {checks.data && (
        <ul className="slist" aria-label="Service checks">
          {list.length === 0 && <li className="slist-empty">No checks. Add one to be told when a website, port or DNS name stops answering, or a certificate is about to expire.</li>}
          {list.length > 0 && shown.length === 0 && <li className="slist-empty">{show === 'failing' && !q ? 'Nothing is failing.' : 'Nothing matches.'}</li>}
          {shown.map(c => {
            const days = certDays(c, now)
            return (
              <li key={c.id} className={c.enabled ? 'slist-row' : 'slist-row off'} onClick={() => setOpen(c.id)}>
                <div><button type="button" className="slist-name check-open" onClick={e => { e.stopPropagation(); setOpen(c.id) }}>{c.name}</button><span className="slist-sub">{KIND_SHORT[c.kind]} <span className="mono">{c.target}</span></span></div>
                <div className="slist-facts">{!c.enabled ? 'Not running' : c.status === 'failed' ? (c.detail || 'Failing') : [c.latency_ms != null && ms(c.latency_ms), c.uptime_24h != null && `${percent(c.uptime_24h)} in 24 h`, days != null && (days < 0 ? 'certificate expired' : `certificate ${days} days`)].filter(Boolean).join(', ') || 'Waiting for its first run'}</div>
                <div className="slist-flags">
                  {!c.enabled && <span className="flag off">Paused</span>}
                  {c.enabled && c.status === 'failed' && <span className="flag warn">Failing</span>}
                  {c.enabled && c.status === 'ok' && c.fails > 0 && <span className="flag warn">{c.fails} of {c.fail_after} failed</span>}
                  {c.enabled && c.status !== 'failed' && days != null && days < c.cert_warn_days && <span className="flag warn">Certificate ends in {days} days</span>}
                </div>
                <div className="slist-side"><span className="slist-when" title="Last run">{c.last_run_at ? ago(c.last_run_at) : 'Not run yet'}</span></div>
              </li>
            )
          })}
        </ul>
      )}
      <Drawer open={adding} wide onClose={() => setAdding(false)} onSubmit={() => create.mutate()} title="Add check"
        sub="It runs from this server, and alerts like any device when it fails."
        footer={<><button className="btn primary" disabled={create.isPending}>Add check</button><button type="button" className="btn" disabled={test.isPending || !form.target} onClick={() => test.mutate(form)}>Test now</button><button type="button" className="btn" onClick={() => setAdding(false)}>Cancel</button></>}>
        {create.isError && <div className="flash" role="alert">{create.error.message}</div>}
        <CheckFields form={form} set={change => { setForm({ ...form, ...change }); test.reset() }} />
        <TestLine test={test} />
      </Drawer>
      {open && <CheckDrawer key={open} id={open} canWrite={canWrite} onClose={() => setOpen('')} />}
    </>
  )
}
