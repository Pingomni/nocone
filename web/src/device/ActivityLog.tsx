import { Status } from '../components/ui'
import { agoShort } from '../lib/format'
import type { Alert, DeviceEvent } from '../lib/types'

// How long ago on one line and the date and time under it, so a narrow column never pushes the
// time over the text beside it.
function When({ at }: { at: string }) {
  const d = new Date(at)
  const recent = Date.now() - d.getTime() < 86400_000
  const clock = d.toLocaleTimeString(undefined, { hour: '2-digit', minute: '2-digit' })
  return (
    <time dateTime={at} title={d.toLocaleString()}>
      <span>{agoShort(at)} ago</span>
      <span className="log-when">{recent ? clock : `${d.toLocaleDateString(undefined, { month: 'short', day: 'numeric' })}, ${clock}`}</span>
    </time>
  )
}

const SEVERITY = { warning: 'warning', serious: 'serious', critical: 'critical' } as const
const LABEL = { warning: 'Warning', serious: 'Serious', critical: 'Critical' } as const

// Alerts and resolved alerts together, newest first, so the story of a problem reads top to bottom.
export function AlertLog({ active, resolved, limit }: { active: Alert[]; resolved: Alert[]; limit?: number }) {
  const rows = [
    ...active.map(a => ({ alert: a, at: a.fired_at ?? a.started_at, open: true })),
    ...resolved.map(a => ({ alert: a, at: a.resolved_at ?? a.started_at, open: false })),
  ].sort((a, b) => b.at.localeCompare(a.at))
  const shown = limit ? rows.slice(0, limit) : rows
  if (shown.length === 0) return <p className="dim">No alerts on this device.</p>
  return (
    <ul className="log">
      {shown.map(({ alert, at, open }) => (
        <li key={`${alert.id}-${open}`} className={open ? alert.severity : 'resolved'}>
          <When at={at} />
          <span className="log-text"><strong>{alert.rule_name}</strong> {alert.message}</span>
          {open ? <Status kind={SEVERITY[alert.severity as keyof typeof SEVERITY] ?? 'warning'}>{LABEL[alert.severity as keyof typeof LABEL] ?? alert.severity}</Status> : <Status kind="good">Resolved</Status>}
        </li>
      ))}
    </ul>
  )
}

export function EventLog({ events, limit }: { events: DeviceEvent[]; limit?: number }) {
  const shown = limit ? events.slice(0, limit) : events
  if (shown.length === 0) return <p className="dim">Nothing has happened yet.</p>
  return (
    <ul className="log">
      {shown.map(event => (
        <li key={event.id} className={event.severity}>
          <When at={event.at} />
          <span className="log-text">{event.message}</span>
        </li>
      ))}
    </ul>
  )
}
