const LINES = 'M9 13L31 32M9 51L31 32M9 32H57'

// The Converge mark: many devices joining into one teal node.
export function BrandMark() {
  return (
    <svg viewBox="0 0 64 64" aria-hidden="true">
      <path d={LINES} fill="none" stroke="currentColor" strokeWidth="6" strokeLinecap="round" strokeLinejoin="round" />
      <circle cx="9" cy="13" r="5" fill="currentColor" />
      <circle cx="9" cy="32" r="5" fill="currentColor" />
      <circle cx="9" cy="51" r="5" fill="currentColor" />
      <circle cx="57" cy="32" r="5.5" fill="var(--accent)" />
    </svg>
  )
}

export function BrandIcon() {
  return (
    <svg viewBox="0 0 64 64" aria-hidden="true">
      <defs>
        <linearGradient id="brand-g" x1="0" y1="0" x2="64" y2="64" gradientUnits="userSpaceOnUse">
          <stop offset="0" stopColor="#0d7f78" />
          <stop offset="1" stopColor="#155e75" />
        </linearGradient>
      </defs>
      <rect width="64" height="64" rx="15" fill="url(#brand-g)" />
      <g transform="translate(8.3 8.3) scale(.74)">
        <path d={LINES} fill="none" stroke="#fff" strokeWidth="7" strokeLinecap="round" strokeLinejoin="round" />
        <circle cx="9" cy="13" r="5" fill="#fff" />
        <circle cx="9" cy="32" r="5" fill="#fff" />
        <circle cx="9" cy="51" r="5" fill="#fff" />
        <circle cx="57" cy="32" r="6" fill="#5eead4" />
      </g>
    </svg>
  )
}

export function Wordmark() {
  return <span>NOC<em>One</em></span>
}
