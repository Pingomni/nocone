import { useEffect, useRef, useState, type FormEvent } from 'react'
import { BrandMark, Wordmark } from '../components/Brand'
import { ApiError, api, type User } from '../lib/api'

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
      <main className="login">
        <div className="login-shell">
          <form className="login-card" onSubmit={submitCode}>
            <div className="login-head">
              <div className="login-brand"><BrandMark /><Wordmark /></div>
              <h1>Two-factor sign-in</h1>
              <p>Enter the 6-digit code from your authenticator app, or a recovery code.</p>
            </div>
            {error && <div className="flash" id="login-error" role="alert">{error}</div>}
            <label className="field">
              Code
              <span className="input-wrap">
                <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true"><rect x="4" y="11" width="16" height="10" rx="2" /><path d="M8 11V7a4 4 0 0 1 8 0v4" /></svg>
                <input className="input" name="code" autoComplete="one-time-code" spellCheck={false} placeholder="123456" required autoFocus aria-describedby={described} value={code} onChange={e => setCode(e.target.value)} />
              </span>
            </label>
            <button className="btn-primary" disabled={busy}>{busy ? 'Checking…' : <>Verify <span aria-hidden="true">&rarr;</span></>}</button>
            <p className="login-help"><button type="button" className="link" onClick={() => { setTicket(''); setError(''); setCode('') }}>Use another account</button></p>
          </form>
          <p className="login-foot">NOCOne &middot; Secure operator access</p>
        </div>
      </main>
    )
  }
  return (
    <main className="login">
      <div className="login-shell">
        <form className="login-card" onSubmit={submit}>
          <div className="login-head">
            <div className="login-brand"><BrandMark /><Wordmark /></div>
            <h1>Welcome back</h1>
            <p>Sign in to your network operations center.</p>
          </div>
          {error && <div className="flash" id="login-error" role="alert">{error}</div>}
          <label className="field">
            Username
            <span className="input-wrap">
              <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true"><circle cx="12" cy="8" r="4" /><path d="M4 21a8 8 0 0 1 16 0" /></svg>
              <input className="input" name="username" autoComplete="username" autoCapitalize="none" spellCheck={false} placeholder="Enter your username" required autoFocus aria-describedby={described} value={username} onChange={e => setUsername(e.target.value)} />
            </span>
          </label>
          <label className="field">
            Password
            <span className="input-wrap">
              <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true"><rect x="4" y="11" width="16" height="10" rx="2" /><path d="M8 11V7a4 4 0 0 1 8 0v4" /></svg>
              <input ref={passwordRef} className="input has-toggle" name="password" type={visible ? 'text' : 'password'} autoComplete="current-password" placeholder="Enter your password" required aria-describedby={described} value={password} onChange={e => setPassword(e.target.value)} />
              <button type="button" className="toggle" aria-pressed={visible} aria-label={visible ? 'Hide password' : 'Show password'} onClick={() => setVisible(v => !v)}>{visible ? 'Hide' : 'Show'}</button>
            </span>
          </label>
          <button className="btn-primary" disabled={busy}>{busy ? 'Signing in…' : <>Sign in <span aria-hidden="true">&rarr;</span></>}</button>
          {sso?.sso && <a className="btn sso" href={sso.url}>{sso.label}</a>}
          <p className="login-help">Need access? Contact your NOCOne administrator.</p>
        </form>
        <p className="login-foot">NOCOne &middot; Secure operator access</p>
      </div>
    </main>
  )
}
