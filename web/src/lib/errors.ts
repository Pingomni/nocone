import { ApiError } from './api'

// Errors in the browser are sent to the server, which keeps each distinct one once with a count
// under Settings → System health. Without this a page that breaks is seen by one person and nobody
// else ever hears of it.

const MAX_PER_VISIT = 10
const sent = new Set<string>()

// Not faults in the app: the first is a browser's own note about layout, the second is all a
// browser tells a page about a script from somewhere else, such as an extension.
const NOISE = /^ResizeObserver loop|^Script error\.?$/

export function reportError(error: unknown, where = '') {
  // An ApiError is the server or the network saying no. The server has its own record of those.
  if (error instanceof ApiError) return
  const message = (error instanceof Error ? `${error.name}: ${error.message}` : String(error)).slice(0, 1000)
  if (!message || NOISE.test(message) || sent.has(message) || sent.size >= MAX_PER_VISIT) return
  sent.add(message)
  const stack = ((error instanceof Error ? error.stack ?? '' : '') + (where ? `\n${where}` : '')).slice(0, 15000)
  // Plain fetch, not the api helper: a failure here must not become another error to report.
  fetch('/api/v1/client-errors', {
    method: 'POST',
    credentials: 'same-origin',
    keepalive: true,
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ message, stack, page: window.location.pathname }),
  }).catch(() => { /* signed out or offline: nothing to do */ })
}

/** Catches what nothing else caught: errors in event handlers and promises nobody awaited. */
export function watchErrors() {
  window.addEventListener('error', event => {
    // An image or script that failed to load arrives here too, without an error. That isn't one.
    if (event.error || event.message) reportError(event.error ?? event.message)
  })
  window.addEventListener('unhandledrejection', event => reportError(event.reason))
}

/** Opens the "Report a problem" panel from anywhere. */
export const openReport = () => window.dispatchEvent(new Event('nocone:report'))
