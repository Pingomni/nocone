// The Pulse mark: a heartbeat running through the O of One, ending in a node. One view of the
// network, always listening. It's drawn in the Pingomni teal, shared with pingomni.com.
const PULSE = 'M6 33H19L25 22L33 44L39 33H50'

export function BrandMark() {
  return (
    <svg viewBox="0 0 64 64" aria-hidden="true">
      <circle cx="32" cy="32" r="19" fill="none" stroke="currentColor" strokeOpacity=".3" strokeWidth="5" />
      <path d={PULSE} fill="none" stroke="currentColor" strokeWidth="5" strokeLinecap="round" strokeLinejoin="round" />
      <circle cx="55" cy="33" r="4.5" fill="var(--accent)" />
    </svg>
  )
}

export function BrandIcon() {
  return (
    <svg viewBox="0 0 64 64" aria-hidden="true">
      <defs><linearGradient id="nocone-icon-fill" x1="0" y1="0" x2="1" y2="1"><stop offset="0" stopColor="#0D7F78" /><stop offset="1" stopColor="#155E75" /></linearGradient></defs>
      <rect width="64" height="64" rx="14" fill="url(#nocone-icon-fill)" />
      <circle cx="32" cy="32" r="19" fill="none" stroke="#fff" strokeOpacity=".35" strokeWidth="5" />
      <path d={PULSE} fill="none" stroke="#fff" strokeWidth="5" strokeLinecap="round" strokeLinejoin="round" />
      <circle cx="55" cy="33" r="4.5" fill="#5EEAD4" />
    </svg>
  )
}

export function Wordmark() {
  return <span>NOC<em>One</em></span>
}
