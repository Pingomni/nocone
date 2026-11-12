import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { useEffect, useState, type FormEvent } from 'react'
import { SignInFrame } from '../components/SignInFrame'
import { Drawer } from '../components/Drawer'
import { Card, Status, usePageTitle } from '../components/ui'
import { api, type User } from '../lib/api'
import { ago } from '../lib/format'
import type { APIToken } from '../lib/types'
import { localZone, ZONES } from '../lib/duty'
import type { Preferences } from '../lib/prefs'
import { brandName } from '../lib/brand'
import { currentSubscription, pushSupported, turnOffPush, turnOnPush, type PushState } from '../lib/push'

const ROLE: Record<User['role'], string> = { admin: 'Administrator', operator: 'Operator', viewer: 'Viewer' }

function PasswordForm({ onDone, submitLabel, hideCard }: { onDone: () => void; submitLabel: string; hideCard?: boolean }) {
  const [current, setCurrent] = useState('')
  const [next, setNext] = useState('')
  const [repeat, setRepeat] = useState('')
  const [error, setError] = useState('')
  const [saved, setSaved] = useState(false)
  const change = useMutation({
    mutationFn: () => api.post('/account/password', { current_password: current, new_password: next }),
    onSuccess: () => {
      setCurrent('')
      setNext('')
      setRepeat('')
      setSaved(true)
      onDone()
    },
    onError: e => setError(e.message),
  })
  function submit(event: FormEvent) {
    event.preventDefault()
    setError('')
    setSaved(false)
    if (next !== repeat) {
      setError("The new passwords don't match.")
      return
    }
    change.mutate()
  }
  const inputClass = 'input'
  return (
    <form className={hideCard ? 'signin-fields' : 'form'} onSubmit={submit}>
      {error && <div className="flash" role="alert">{error}</div>}
      {saved && <div className="saved" role="status">Password changed. Your other sessions have been signed out.</div>}
      <label className="field">{hideCard ? 'Temporary password' : 'Current password'}<input className={inputClass} type="password" required autoComplete="current-password" value={current} onChange={e => setCurrent(e.target.value)} /></label>
      <label className="field">New password <span className="hint">At least 12 characters.</span><input className={inputClass} type="password" required minLength={12} autoComplete="new-password" value={next} onChange={e => setNext(e.target.value)} /></label>
      <label className="field">Repeat new password<input className={inputClass} type="password" required minLength={12} autoComplete="new-password" value={repeat} onChange={e => setRepeat(e.target.value)} /></label>
      {hideCard
        ? <button className="btn primary signin-go" disabled={change.isPending}>{change.isPending ? 'Saving…' : submitLabel}</button>
        : <div className="form-actions"><button className="btn primary" disabled={change.isPending}>{change.isPending ? 'Saving…' : submitLabel}</button></div>}
    </form>
  )
}

// A tenant can require two-factor sign-in, and the server allows nothing else until it's on.
export function ForceTwoFactor({ user, onDone, onSignOut }: { user: User; onDone: () => void; onSignOut: () => void }) {
  usePageTitle('Set up two-factor sign-in')
  const [busy, setBusy] = useState(false)
  return (
    <SignInFrame busy={busy} wide>
      <div className="signin-form">
        <h1>Set up two-factor sign-in</h1>
        <p className="signin-hint">Your organization asks for a code from an authenticator app at each sign-in, as well as your password. Setting it up takes about a minute.</p>
        <TwoFactorCard user={user} onChanged={onDone} bare onBusy={setBusy} />
        <SignOutLink onSignOut={onSignOut} username={user.username} />
      </div>
    </SignInFrame>
  )
}

export function ForcePasswordChange({ user, onDone, onSignOut }: { user: User; onDone: () => void; onSignOut: () => void }) {
  usePageTitle('Change your password')
  return (
    <SignInFrame>
      <div className="signin-form">
        <h1>Choose a new password</h1>
        <p className="signin-hint">An administrator set your password. Choose your own to continue.</p>
        <PasswordForm onDone={onDone} submitLabel="Save and continue" hideCard />
        <SignOutLink onSignOut={onSignOut} username={user.username} />
      </div>
    </SignInFrame>
  )
}

function SignOutLink({ username, onSignOut }: { username: string; onSignOut: () => void }) {
  return <p className="signin-who">Signed in as <strong>{username}</strong>. <button type="button" className="signin-quiet" onClick={() => void api.post('/auth/logout').finally(onSignOut)}>Sign out</button></p>
}

// In bare mode it's one step of signing in: no card around it, and the recovery codes stay on
// screen until they've been saved, rather than vanishing as the app opens.
function TwoFactorCard({ user, onChanged, bare = false, onBusy }: { user: User; onChanged: () => void; bare?: boolean; onBusy?: (busy: boolean) => void }) {
  const [password, setPassword] = useState('')
  const [code, setCode] = useState('')
  const [error, setError] = useState('')
  const [setup, setSetup] = useState<{ key: string; qr_png: string } | null>(null)
  const [codes, setCodes] = useState<string[] | null>(null)
  const begin = useMutation({
    mutationFn: () => api.post<{ key: string; qr_png: string }>('/account/2fa/setup', { password }),
    onSuccess: result => { setSetup(result); setPassword(''); setError('') },
    onError: e => setError(e.message),
  })
  const enable = useMutation({
    mutationFn: () => api.post<{ recovery_codes: string[] }>('/account/2fa/enable', { code }),
    onSuccess: result => { setCodes(result.recovery_codes); setSetup(null); setCode(''); setError(''); if (!bare) onChanged() },
    onError: e => setError(e.message),
  })
  const disable = useMutation({
    mutationFn: () => api.post('/account/2fa/disable', { password }),
    onSuccess: () => { setPassword(''); setError(''); setCodes(null); onChanged() },
    onError: e => setError(e.message),
  })

  function downloadCodes() {
    if (!codes) return
    const url = URL.createObjectURL(new Blob([`${brandName()} recovery codes for ${user.username}\nEach code works once.\n\n${codes.join('\n')}\n`], { type: 'text/plain' }))
    const link = document.createElement('a')
    link.href = url
    link.download = 'nocone-recovery-codes.txt'
    link.click()
    URL.revokeObjectURL(url)
  }

  const pending = begin.isPending || enable.isPending
  useEffect(() => { onBusy?.(pending) }, [pending, onBusy])
  const body = (
      <div className={bare ? 'signin-fields' : 'form'}>
        {error && <div className="flash" role="alert">{error}</div>}
        {codes && (
          <div>
            <div className="warn" role="status">Save these recovery codes now. They won't be shown again, and each one works once if you lose your authenticator.</div>
            <ul className="codes mono" style={{ marginTop: 12 }}>{codes.map(c => <li key={c}>{c}</li>)}</ul>
            <div className="form-actions">
              <button type="button" className="btn" onClick={downloadCodes}>Download codes</button>
              {bare && <button type="button" className="btn primary" onClick={onChanged}>I've saved them, continue</button>}
            </div>
          </div>
        )}
        {setup ? (
          <form className="form" onSubmit={e => { e.preventDefault(); enable.mutate() }}>
            <div className="qr">
              <img src={setup.qr_png} alt={`QR code to add ${brandName()} to an authenticator app`} />
              <div style={{ flex: '1 1 220px', minWidth: 0 }}>
                <p style={{ marginTop: 0 }}>Scan this with an authenticator app, or enter the key by hand.</p>
                <code className="code-key mono">{setup.key}</code>
              </div>
            </div>
            <label className="field">Code from your app<input className="input" required inputMode="numeric" autoComplete="one-time-code" autoFocus maxLength={6} placeholder="123456" value={code} onChange={e => setCode(e.target.value)} /></label>
            <div className="form-actions">
              <button className="btn primary" disabled={enable.isPending}>Turn on</button>
              <button type="button" className="btn" onClick={() => { setSetup(null); setError('') }}>Cancel</button>
            </div>
          </form>
        ) : codes && bare ? null : (
          <form className="form" onSubmit={e => { e.preventDefault(); if (user.two_factor_enabled) disable.mutate(); else begin.mutate() }}>
            <p style={{ margin: 0 }} className="dim">{user.two_factor_enabled ? 'Enter your password to turn two-factor sign-in off.' : 'Protect your account with a code from an authenticator app. Enter your password to start.'}</p>
            <label className="field">Password<input className="input" type="password" required autoComplete="current-password" value={password} onChange={e => setPassword(e.target.value)} /></label>
            <div className="form-actions">
              <button className={user.two_factor_enabled ? 'btn danger' : 'btn primary'} disabled={begin.isPending || disable.isPending}>{user.two_factor_enabled ? 'Turn off' : 'Set up'}</button>
            </div>
          </form>
        )}
      </div>
  )
  if (bare) return body
  return (
    <Card title="Two-factor sign-in" note={user.two_factor_enabled ? <Status kind="good">On</Status> : <Status kind="off">Off</Status>}>
      {body}
    </Card>
  )
}

function TokensCard({ user }: { user: User }) {
  const queryClient = useQueryClient()
  const tokens = useQuery({ queryKey: ['tokens'], queryFn: () => api.get<APIToken[]>('/account/tokens') })
  const [name, setName] = useState('')
  const [access, setAccess] = useState<'read' | 'limited' | 'full'>('read')
  const [chosen, setChosen] = useState<string[]>([])
  const [networks, setNetworks] = useState('')
  // What this person may do beyond reading, which a token can be limited to part of.
  const mine = useQuery({ queryKey: ['account-permissions'], queryFn: () => api.get<{ id: string; text: string }[]>('/account/permissions') })
  const label = (id: string) => mine.data?.find(p => p.id === id)?.text ?? id
  const [days, setDays] = useState('90')
  const [created, setCreated] = useState('')
  const [error, setError] = useState('')
  const refresh = () => queryClient.invalidateQueries({ queryKey: ['tokens'] })
  const create = useMutation({
    mutationFn: () => api.post<{ token: string }>('/account/tokens', { name, read_only: access === 'read', limited: access === 'limited', permissions: access === 'limited' ? chosen : [], networks: networks.split(/[\s,]+/).filter(Boolean), days: Number(days) }),
    onSuccess: result => { setCreated(result.token); setName(''); setError(''); refresh() },
    onError: e => setError(e.message),
  })
  const revoke = useMutation({ mutationFn: (id: string) => api.delete(`/account/tokens/${id}`), onSettled: refresh })
  const [adding, setAdding] = useState(false)
  return (
    <Card title="API tokens" note={<button type="button" className="btn small" onClick={() => { setError(''); setCreated(''); setName(''); create.reset(); setAdding(true) }}>Create token</button>}>
      {tokens.data && (
        <ul className="slist static flat" aria-label="API tokens">
          {tokens.data.length === 0 && <li className="slist-empty">No tokens. Create one for a script or integration that calls {brandName()}'s API as you.</li>}
          {tokens.data.map(t => (
            <li key={t.id} className="slist-row">
              <div><span className="slist-name">{t.name}</span><span className="slist-sub">{t.read_only ? 'Read only' : t.limited ? `Reads, and can ${t.permissions.map(p => label(p).replace(/^./, c => c.toLowerCase())).join('; ')}` : 'Everything you can do'}, {t.expires_at ? `expires ${new Date(t.expires_at).toLocaleDateString()}` : 'never expires'}{t.networks.length > 0 && `, only from ${t.networks.join(', ')}`}</span></div>
              <div className="slist-facts">{t.last_used_at ? `Used ${ago(t.last_used_at)}${t.last_used_ip ? ` from ${t.last_used_ip}` : ''}` : 'Not used yet'}</div>
              <div className="slist-flags" />
              <div className="slist-side"><button type="button" className="btn small" disabled={revoke.isPending} onClick={() => revoke.mutate(t.id)}>Revoke</button></div>
            </li>
          ))}
        </ul>
      )}
      <Drawer open={adding} onClose={() => setAdding(false)} title={created ? 'Copy your token' : 'Create token'}
        sub={created ? "It isn't shown again. Send it in the Authorization header as Bearer <token>." : 'It acts as you, with all or part of your access.'}
        onSubmit={created ? undefined : () => { setError(''); create.mutate() }}
        footer={created ? <button type="button" className="btn primary" onClick={() => setAdding(false)}>Done</button> : <><button className="btn primary" disabled={create.isPending}>Create token</button><button type="button" className="btn" onClick={() => setAdding(false)}>Cancel</button></>}>
        {error && <div className="flash" role="alert">{error}</div>}
        {created ? <div className="field">Token<pre className="token-box"><code>{created}</code></pre></div> : (
          <>
            <label className="field">Name<input className="input" required autoFocus maxLength={128} value={name} onChange={e => setName(e.target.value)} placeholder="Backup script" /></label>
            <label className="field">Expires in (days)<input className="input" required type="number" min={0} max={3650} value={days} onChange={e => setDays(e.target.value)} /><span className="hint">0 never expires.</span></label>
            {(mine.data?.length ?? 0) > 0 && (
              <fieldset className="rule-action">
                <legend>What it may do</legend>
                <label className={access === 'read' ? 'rule-choice on' : 'rule-choice'}>
                  <input type="radio" name="token-access" checked={access === 'read'} onChange={() => setAccess('read')} />
                  <span className="rule-choice-title">Read only</span>
                  <span className="rule-choice-text">See what you can see. Change nothing.</span>
                </label>
                <label className={access === 'limited' ? 'rule-choice on' : 'rule-choice'}>
                  <input type="radio" name="token-access" checked={access === 'limited'} onChange={() => setAccess('limited')} />
                  <span className="rule-choice-title">Read, and only what you tick</span>
                  <span className="rule-choice-text">Best for a script with one job. It can never manage users or settings.</span>
                </label>
                <label className={access === 'full' ? 'rule-choice on' : 'rule-choice'}>
                  <input type="radio" name="token-access" checked={access === 'full'} onChange={() => setAccess('full')} />
                  <span className="rule-choice-title">Everything you can do</span>
                  <span className="rule-choice-text">{user.role === 'admin' ? 'Including managing users and settings. Keep it somewhere safe.' : 'Whatever your role allows, now and later.'}</span>
                </label>
              </fieldset>
            )}
            {access === 'limited' && (
              <fieldset className="drawer-checks">
                <legend>It may</legend>
                {mine.data?.map(p => (
                  <label className="check" key={p.id}><input type="checkbox" checked={chosen.includes(p.id)} onChange={e => setChosen(e.target.checked ? [...chosen, p.id] : chosen.filter(x => x !== p.id))} /> {p.text}</label>
                ))}
              </fieldset>
            )}
            <label className="field">Only from these networks <span className="hint">Optional. Addresses or prefixes, separated by spaces, such as 203.0.113.10 or 10.0.0.0/8. From anywhere else the token is refused.</span>
              <input className="input mono" spellCheck={false} value={networks} onChange={e => setNetworks(e.target.value)} placeholder="Anywhere" /></label>
          </>
        )}
      </Drawer>
    </Card>
  )
}

const START_PAGES: [string, string][] = [['', 'Network overview'], ['/alerts', 'Alerts'], ['/problems', 'Problems'], ['/devices', 'Devices'], ['/map', 'Map'], ['/dashboard', 'Dashboards']]

// Your own display choices. Saving reloads the page, so everything already on screen follows them.
// Alerts as notifications on this device, also while the app is closed. Each browser is turned
// on by the person using it, because the browser asks them for permission.
function NotificationsCard() {
  const queryClient = useQueryClient()
  const supported = pushSupported()
  const state = useQuery({ queryKey: ['push'], queryFn: () => api.get<PushState>('/push'), enabled: supported })
  const [here, setHere] = useState<string | null>(null)
  const [error, setError] = useState('')
  const [notice, setNotice] = useState('')
  const look = () => currentSubscription().then(s => setHere(s?.endpoint ?? '')).catch(() => setHere(''))
  useEffect(() => { void look() }, [])
  const done = () => { setError(''); void look(); void queryClient.invalidateQueries({ queryKey: ['push'] }) }
  const fail = (e: Error) => { setNotice(''); setError(e.message) }
  const on = useMutation({ mutationFn: () => turnOnPush(state.data?.public_key ?? ''), onSuccess: () => { done(); setNotice('Notifications are on in this browser.') }, onError: fail })
  const off = useMutation({ mutationFn: turnOffPush, onSuccess: () => { done(); setNotice('') }, onError: fail })
  const remove = useMutation({ mutationFn: (id: string) => api.post('/push/devices/remove', { id }), onSuccess: done, onError: fail })
  const test = useMutation({ mutationFn: () => api.post('/push/test', {}), onSuccess: () => { setError(''); setNotice('Sent. It should appear within a few seconds.') }, onError: fail })
  const devices = state.data?.devices ?? []
  // This browser counts as on only when the server knows it too.
  const isOn = !!here && devices.length > 0 && state.isSuccess
  const iphone = /iPhone|iPad/.test(navigator.userAgent)
  return (
    <Card title="Notifications on this device" note="Alerts appear here even when the app is closed">
      {!supported ? (
        <p className="dim">{iphone ? `On an iPhone or iPad, add ${brandName()} to the home screen first (Share, then Add to Home Screen), open it from there, and come back to this page.` : "This browser can't show notifications from web apps. Chrome, Edge and Firefox can."}</p>
      ) : (
        <>
          {error && <div className="flash" role="alert">{error}</div>}
          {notice && <p className="push-notice" role="status">{notice}</p>}
          <div className="push-actions">
            {isOn
              ? <button type="button" className="btn" disabled={off.isPending} onClick={() => off.mutate()}>Turn off in this browser</button>
              : <button type="button" className="btn primary" disabled={on.isPending || !state.data} onClick={() => on.mutate()}>{on.isPending ? 'Turning on…' : 'Turn on in this browser'}</button>}
            {devices.length > 0 && <button type="button" className="btn" disabled={test.isPending} onClick={() => test.mutate()}>Send a test</button>}
          </div>
          {devices.length > 0 && (
            <div className="tbl"><table>
              <thead><tr><th>Where</th><th>Carried by</th><th>Turned on</th><th>Last notification</th><th><span className="sr-only">Remove</span></th></tr></thead>
              <tbody>
                {devices.map(d => (
                  <tr key={d.id}>
                    <td>{d.label || 'Browser'}</td>
                    <td className="dim">{d.service}</td>
                    <td className="dim nw">{ago(d.created_at)}</td>
                    <td className="dim">{d.last_error ? <span className="push-error">{d.last_error}</span> : d.last_sent_at ? ago(d.last_sent_at) : 'None yet'}</td>
                    <td className="num"><button type="button" className="btn small" disabled={remove.isPending} onClick={() => remove.mutate(d.id)}>Remove</button></td>
                  </tr>
                ))}
              </tbody>
            </table></div>
          )}
          <p className="hint">Which alerts arrive is set by an administrator: a contact of the type "App notification" under Alerts, Contacts. The alert travels sealed through the browser maker's notification service, which can deliver it but not read it.</p>
        </>
      )}
    </Card>
  )
}

function DisplayCard() {
  const saved = useQuery({ queryKey: ['preferences'], queryFn: () => api.get<Preferences>('/account/preferences') })
  const dashboards = useQuery({ queryKey: ['dashboards'], queryFn: () => api.get<{ id: string; name: string }[]>('/dashboards') })
  const [draft, setDraft] = useState<Preferences | null>(null)
  const [sample] = useState(() => new Date())
  const p = draft ?? saved.data
  const save = useMutation({
    mutationFn: (next: Preferences) => api.put<Preferences>('/account/preferences', next),
    onSuccess: () => window.location.reload(),
  })
  if (!p) return null
  const set = (change: Partial<Preferences>) => { save.reset(); setDraft({ ...p, ...change }) }
  const browserZone = localZone()
  return (
    <Card title="Display" note="Only for you">
      <form className="form" onSubmit={e => { e.preventDefault(); save.mutate(p) }}>
        {save.isError && <div className="flash" role="alert">{save.error.message}</div>}
        <div className="row even">
          <label className="field">Timezone <span className="hint">Times everywhere in {brandName()} are shown in it.</span>
            <select className="input" value={p.tz} onChange={e => set({ tz: e.target.value })}>
              <option value="">This browser's ({browserZone})</option>
              {ZONES.map(z => <option key={z}>{z}</option>)}
            </select>
          </label>
          <label className="field">Clock
            <select className="input" value={p.clock} onChange={e => set({ clock: e.target.value as Preferences['clock'] })}>
              <option value="">This browser's habit</option>
              <option value="24">24-hour, such as 18:30</option>
              <option value="12">12-hour, such as 6:30 PM</option>
            </select>
          </label>
        </div>
        <div className="row even">
          <label className="field">Traffic in <span className="hint">Link speeds stay in bits, as links are sold that way.</span>
            <select className="input" value={p.units || 'bits'} onChange={e => set({ units: e.target.value as Preferences['units'] })}>
              <option value="bits">Bits a second, such as 120 Mbps</option>
              <option value="bytes">Bytes a second, such as 15 MB/s</option>
            </select>
          </label>
          <label className="field">Start page <span className="hint">Where you land after signing in.</span>
            <select className="input" value={p.start_page} onChange={e => set({ start_page: e.target.value })}>
              {START_PAGES.map(([v, label]) => <option key={v} value={v}>{label}</option>)}
              {!!dashboards.data?.length && <optgroup label="A dashboard">{dashboards.data.map(d => <option key={d.id} value={`/dashboard?d=${d.id}`}>{d.name}</option>)}</optgroup>}
            </select>
          </label>
        </div>
        <p className="dim display-sample">Now it reads {sample.toLocaleString(undefined, { timeZone: p.tz || undefined, hour12: p.clock ? p.clock === '12' : undefined, dateStyle: 'medium', timeStyle: 'short' })}. Saved table views are kept for you too: use Views beside a table's search.</p>
        <div className="form-actions"><button className="btn primary" disabled={!draft || save.isPending}>{save.isPending ? 'Saving…' : 'Save display'}</button></div>
      </form>
    </Card>
  )
}

export function Account({ user, onChanged }: { user: User; onChanged: () => void }) {
  usePageTitle('Your account')
  return (
    <>
      <div className="head"><h1>Your account<span className="sub">{user.display_name || user.username} · {ROLE[user.role]}</span></h1></div>
      <div className="stack">
        <DisplayCard />
        <NotificationsCard />
        <Card title="Change password"><PasswordForm onDone={onChanged} submitLabel="Change password" /></Card>
        <TwoFactorCard user={user} onChanged={onChanged} />
        <TokensCard user={user} />
      </div>
    </>
  )
}
