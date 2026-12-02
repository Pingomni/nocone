import { useEffect, useRef, useState, type FormEvent } from 'react'
import { SignInFrame as Frame } from '../components/SignInFrame'
import { ApiError, api, type User } from '../lib/api'
import { brandName } from '../lib/brand'

export function Login({ onSignedIn }: { onSignedIn: (user: User) => void }) {
  const [username, setUsername] = useState('')
  const [password, setPassword] = useState('')
  const [visible, setVisible] = useState(false)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState(() => ssoError(new URLSearchParams(window.location.search).get('sso_error')))
  const passwordRef = useRef<HTMLInputElement>(null)
  const [ticket, setTicket] = useState('')
  const [code, setCode] = useState('')
  const [sso, setSso] = useState<{ sso: boolean; label?: string; url?: string } | null>(null)

  useEffect(() => {
    document.title = `Sign in - ${brandName()}`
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

// The server sends one of these after a failed single sign-on. Anything else in the address is
// replaced, so a crafted link can't put its own words on the sign-in page.
const SSO_ERRORS = [
  'Sign-in timed out. Try again.',
  "Sign-in couldn't be verified. Try again.",
  'The identity provider refused the sign-in.',
  'A local account already uses this username. Ask an administrator to resolve it.',
  'This account is disabled.',
  "You haven't been given access here. Ask an administrator.",
  'Sign-in failed. Try again, or ask an administrator.',
]
function ssoError(value: string | null) {
  if (!value) return ''
  return SSO_ERRORS.includes(value) ? value : 'Sign-in failed. Try again, or ask an administrator.'
}
