import { useEffect, useRef, useState, type FormEvent, type ReactNode } from 'react'
import { BrandIcon, Wordmark } from '../components/Brand'
import { ApiError, api, type User } from '../lib/api'

// The Pulse mark at the scale of the room: the ring of One, and a heartbeat line that comes in
// from the edge, spikes inside the ring and ends in the node where the form begins. It draws
// itself once as the page opens, and the node beats while a sign-in is being checked.
function Trace({ busy }: { busy: boolean }) {
  // The node lands once; after a sign-in attempt it stays put rather than landing again.
  const [tried, setTried] = useState(false)
  if (busy && !tried) setTried(true)
  return (
    <svg className="signin-trace" viewBox="0 0 628 320" preserveAspectRatio="xMaxYMid meet" aria-hidden="true">
      <defs>
        {/* The signal warms from the line's grey into NOCOne blue as it reaches the form. */}
        <linearGradient id="signin-signal" x1="0" x2="628" y1="0" y2="0" gradientUnits="userSpaceOnUse">
          <stop offset="0.3" className="signin-stop-cold" />
          <stop offset="1" className="signin-stop-warm" />
        </linearGradient>
        {/* A faint graticule, as on a scope's screen, fading out away from the ring. */}
        <pattern id="signin-grid" width="24" height="24" patternUnits="userSpaceOnUse" x="-12" y="-4">
          <circle cx="12" cy="12" r="1.3" className="signin-dot" />
        </pattern>
        <radialGradient id="signin-fade" cx="300" cy="160" r="300" gradientUnits="userSpaceOnUse">
          <stop offset="0" stopColor="#fff" stopOpacity="1" />
          <stop offset="1" stopColor="#fff" stopOpacity="0" />
        </radialGradient>
        <mask id="signin-mask"><rect x="-300" y="-140" width="1000" height="600" fill="url(#signin-fade)" /></mask>
      </defs>
      <rect x="-300" y="-140" width="1000" height="600" fill="url(#signin-grid)" mask="url(#signin-mask)" />
      <circle className="signin-ring" cx="300" cy="160" r="118" />
      <path className="signin-lead" d="M-2400 160H0" />
      <path className="signin-line" pathLength={1} d="M0 160H220L262 76L316 250L352 160H628" stroke="url(#signin-signal)" />
      <circle className="signin-halo" cx="628" cy="160" r="19" />
      <circle className={busy ? 'signin-node beating' : tried ? 'signin-node settled' : 'signin-node'} cx="628" cy="160" r="10" />
    </svg>
  )
}

function Frame({ busy, children }: { busy: boolean; children: ReactNode }) {
  return (
    <main className="signin">
      <Trace busy={busy} />
      <div className="signin-side">
        <div className="signin-panel">
          <div className="signin-word"><BrandIcon /><Wordmark /></div>
          {children}
        </div>
        <p className="signin-host">Signing in to <strong>{window.location.host}</strong></p>
      </div>
    </main>
  )
}

export function Login({ onSignedIn }: { onSignedIn: (user: User) => void }) {
  const [username, setUsername] = useState('')
  const [password, setPassword] = useState('')
  const [visible, setVisible] = useState(false)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState(() => new URLSearchParams(window.location.search).get('sso_error') ?? '')
  const passwordRef = useRef<HTMLInputElement>(null)
  const [ticket, setTicket] = useState('')
  const [code, setCode] = useState('')
  const [sso, setSso] = useState<{ sso: boolean; label?: string; url?: string } | null>(null)

  useEffect(() => {
    document.title = 'Sign in - NOCOne'
    api.get<{ sso: boolean; label?: string; url?: string }>('/auth/options').then(setSso, () => setSso(null))
    if (window.location.search.includes('sso_error')) window.history.replaceState(null, '', window.location.pathname)
  }, [])

  async function submit(event: FormEvent) {
    event.preventDefault()
    setBusy(true)
    setError('')
    try {
      const result = await api.post<User | { two_factor_required: true; ticket: string }>('/auth/login', { username, password })
      if ('two_factor_required' in result) {
        setTicket(result.ticket)
        setPassword('')
        setBusy(false)
        return
      }
      onSignedIn(result)
    } catch (e) {
      setError(e instanceof ApiError ? e.message : 'Something went wrong. Try again.')
      setPassword('')
      setBusy(false)
      passwordRef.current?.focus()
    }
  }

  async function submitCode(event: FormEvent) {
    event.preventDefault()
    setBusy(true)
    setError('')
    try {
      onSignedIn(await api.post<User>('/auth/login/verify', { ticket, code }))
    } catch (e) {
      const failure = e instanceof ApiError ? e : null
      setError(failure?.message ?? 'Something went wrong. Try again.')
      setCode('')
      setBusy(false)
      if (failure?.data?.restart) setTicket('')
    }
  }

  const described = error ? 'login-error' : undefined
  if (ticket) {
    return (
      <Frame busy={busy}>
        <form className="signin-form" onSubmit={submitCode}>
          <h1>Enter your code</h1>
          <p className="signin-hint">The 6-digit code from your authenticator app, or one of your recovery codes.</p>
          {error && <div className="flash" id="login-error" role="alert">{error}</div>}
          <label className="field">Code
            <input className="input signin-code" name="code" autoComplete="one-time-code" inputMode="numeric" spellCheck={false} required autoFocus aria-describedby={described} value={code} onChange={e => setCode(e.target.value)} />
          </label>
          <button className="btn primary signin-go" disabled={busy}>{busy ? 'Checking…' : 'Verify'}</button>
          <button type="button" className="signin-quiet" onClick={() => { setTicket(''); setError(''); setCode('') }}>Use another account</button>
        </form>
      </Frame>
    )
  }
  return (
    <Frame busy={busy}>
      <form className="signin-form" onSubmit={submit}>
        <h1>Sign in</h1>
        <p className="signin-hint">Use the account your administrator gave you.</p>
        {error && <div className="flash" id="login-error" role="alert">{error}</div>}
        <label className="field">Username
          <input className="input" name="username" autoComplete="username" autoCapitalize="none" spellCheck={false} required autoFocus aria-describedby={described} value={username} onChange={e => setUsername(e.target.value)} />
        </label>
        <label className="field">Password
          <span className="signin-password">
            <input ref={passwordRef} className="input" name="password" type={visible ? 'text' : 'password'} autoComplete="current-password" required aria-describedby={described} value={password} onChange={e => setPassword(e.target.value)} />
            <button type="button" className="signin-show" aria-pressed={visible} aria-label={visible ? 'Hide password' : 'Show password'} onClick={() => setVisible(v => !v)}>{visible ? 'Hide' : 'Show'}</button>
          </span>
        </label>
        <button className="btn primary signin-go" disabled={busy}>{busy ? 'Signing in…' : 'Sign in'}</button>
        {sso?.sso && <a className="btn signin-sso" href={sso.url}>{sso.label}</a>}
      </form>
    </Frame>
  )
}
