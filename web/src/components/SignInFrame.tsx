import { useState, type ReactNode } from 'react'
import { BrandIcon, Wordmark } from './Brand'
import { getBrand } from '../lib/brand'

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

/** The way in: sign-in and the steps right after it, such as a forced password change. */
export function SignInFrame({ busy = false, wide = false, children }: { busy?: boolean; wide?: boolean; children: ReactNode }) {
  const brand = getBrand()
  return (
    <main className={wide ? 'signin wide' : 'signin'}>
      <Trace busy={busy} />
      <div className="signin-side">
        <div className="signin-panel">
          <div className="signin-word"><BrandIcon /><Wordmark /></div>
          {children}
        </div>
        <p className="signin-host">Signing in to <strong>{window.location.host}</strong></p>
        {brand.login_note && <p className="signin-note">{brand.login_note}</p>}
        {brand.support_url && <p className="signin-help"><a href={brand.support_url} rel="noreferrer noopener" target={brand.support_url.startsWith('mailto:') ? undefined : '_blank'}>Get help signing in</a></p>}
      </div>
    </main>
  )
}
