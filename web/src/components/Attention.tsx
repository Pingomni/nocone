import { useMutation, useQueryClient } from '@tanstack/react-query'
import { ChevronRight, Network } from 'lucide-react'
import { useState } from 'react'
import { Link } from 'react-router-dom'
import { Affects } from './Affects'
import { api } from '../lib/api'
import { refreshIncidents } from '../lib/incidents'
import { agoShort, count } from '../lib/format'
import type { Alert, Problem } from '../lib/types'
import { AlertTable, alertSilenced } from '../pages/Alerts'
import { Status } from './ui'

const RANK = { critical: 0, serious: 1, warning: 2 } as const
const LABEL = { critical: 'Critical', serious: 'Serious', warning: 'Warning' } as const
type Severity = keyof typeof RANK

export interface AlertGroup { key: string; deviceId: string; device: string; rule: string; severity: Severity; alerts: Alert[]; since: string; fresh: number }

function worst(alerts: Alert[]): Severity {
  return alerts.reduce<Severity>((best, a) => (RANK[a.severity as Severity] < RANK[best] ? a.severity as Severity : best), 'warning')
}

const isFresh = (a: Alert) => !a.acked_at && !alertSilenced(a) && a.state !== 'pending'

// The same kind of alert on one device is one thing to deal with, however many ports it covers.
export function groupAlerts(alerts: Alert[]): AlertGroup[] {
  const groups = new Map<string, Alert[]>()
  for (const a of alerts) {
    const key = `${a.device_id}|${a.rule_name}`
    groups.set(key, [...(groups.get(key) ?? []), a])
  }
  return [...groups].map(([key, list]) => ({
    key,
    deviceId: list[0].device_id,
    device: list[0].device_name,
    rule: list[0].rule_name,
    severity: worst(list),
    alerts: list,
    since: list.map(a => a.fired_at ?? a.started_at).sort()[0],
    fresh: list.filter(isFresh).length,
  }))
}

function GroupRow({ group, canAck, nested }: { group: AlertGroup; canAck: boolean; nested?: boolean }) {
  const [open, setOpen] = useState(false)
  const queryClient = useQueryClient()
  const ackAll = useMutation({
    mutationFn: async () => {
      for (const a of group.alerts.filter(item => !item.acked_at)) await api.post(`/alerts/${a.id}/ack`)
    },
    onSettled: () => {
      refreshIncidents(queryClient)
    },
  })
  const one = group.alerts.length === 1
  const title = one ? group.alerts[0].message : `${count(group.alerts.length)} alerts: ${group.rule}`
  return (
    <li className={`attention ${group.severity}${group.fresh === 0 ? ' handled' : ''}${nested ? ' nested' : ''}`}>
      <div className="attention-head">
        <button type="button" className="attention-toggle" aria-expanded={open} aria-label={`${open ? 'Hide' : 'Show'} details of ${title}`} onClick={() => setOpen(!open)}><ChevronRight size={16} aria-hidden="true" /></button>
        <Status kind={group.severity}>{LABEL[group.severity]}</Status>
        <span className="attention-title"><strong>{title}</strong>
          <small>
            {!nested && (group.deviceId ? <Link to={`/devices/${group.deviceId}`}>{group.device}</Link> : group.device)}
            {!nested && group.deviceId && <Affects deviceId={group.deviceId} portId={one && group.alerts[0].entity_type === 'port' ? group.alerts[0].entity_key : undefined} />}
            <span title={new Date(group.since).toLocaleString()}>For {agoShort(group.since)}</span>
            <span>{group.fresh === 0 ? 'All handled' : group.fresh === group.alerts.length ? (one ? 'New' : 'All new') : `${count(group.fresh)} new`}</span>
          </small>
        </span>
        {canAck && group.alerts.some(a => !a.acked_at) && <button type="button" className="btn small" disabled={ackAll.isPending} onClick={() => ackAll.mutate()}>{ackAll.isPending ? 'Working…' : one ? 'Acknowledge' : 'Acknowledge all'}</button>}
      </div>
      {ackAll.isError && <div className="notice" role="alert">{ackAll.error.message}</div>}
      {open && <div className="attention-body"><AlertTable alerts={group.alerts} canAck={canAck} hideDevice={Boolean(group.deviceId)} /></div>}
    </li>
  )
}

const CLOSE_HINT = 'Takes it off the list. If it is still happening, it opens again at the next check, within a minute.'

function ProblemRow({ problem, related, canAck }: { problem: Problem; related: AlertGroup[]; canAck: boolean }) {
  const [open, setOpen] = useState(false)
  const queryClient = useQueryClient()
  const ack = useMutation({ mutationFn: () => api.post(`/problems/${problem.id}/ack`), onSettled: () => refreshIncidents(queryClient) })
  const close = useMutation({ mutationFn: () => api.post(`/problems/${problem.id}/close`), onSettled: () => queryClient.invalidateQueries({ queryKey: ['problems'] }) })
  const alertCount = related.reduce((sum, g) => sum + g.alerts.length, 0)
  return (
    <li className={`attention ${problem.severity}${problem.acked_at ? ' handled' : ''}`}>
      <div className="attention-head">
        <button type="button" className="attention-toggle" aria-expanded={open} aria-label={`${open ? 'Hide' : 'Show'} details of ${problem.title}`} onClick={() => setOpen(!open)}><ChevronRight size={16} aria-hidden="true" /></button>
        <Status kind={problem.severity}>{LABEL[problem.severity]}</Status>
        <span className="attention-title"><strong><Link className="problem-title" to={`/problems/${problem.id}`}>{problem.title}</Link></strong>
          <small>
            {problem.device_id ? <Link to={`/devices/${problem.device_id}`}>{problem.device_name}</Link> : <span className="problem-scope"><Network size={13} aria-hidden="true" /> Whole network</span>}
            {problem.device_id && <Affects deviceId={problem.device_id} />}
            {problem.opened_at && <span title={new Date(problem.opened_at).toLocaleString()}>For {agoShort(problem.opened_at)}</span>}
            {alertCount > 0 && <span>{count(alertCount)} more {alertCount === 1 ? 'alert' : 'alerts'} on this device</span>}
            {problem.acked_at && <span>Acknowledged by {problem.acked_by}</span>}
          </small>
        </span>
        {canAck && (
          <span className="attention-actions">
            {!problem.acked_at && <button type="button" className="btn small" disabled={ack.isPending} onClick={() => ack.mutate()}>Acknowledge</button>}
            <button type="button" className="btn small" disabled={close.isPending} title={CLOSE_HINT} onClick={() => close.mutate()}>Close</button>
          </span>
        )}
      </div>
      {ack.isError && <div className="notice" role="alert">{ack.error.message}</div>}
      {close.isError && <div className="notice" role="alert">{close.error.message}</div>}
      {open && (
        <div className="attention-body">
          <p>{problem.cause}</p>
          {problem.advice && <p><span className="dim">What to check:</span> {problem.advice}</p>}
          {problem.evidence.filter(Boolean).length > 0 && <ul className="problem-evidence">{problem.evidence.filter(Boolean).map(line => <li key={line}>{line}</li>)}</ul>}
          {related.length > 0 && <ul className="attention-list nested-list">{related.map(g => <GroupRow key={g.key} group={g} canAck={canAck} nested />)}</ul>}
        </div>
      )}
    </li>
  )
}

// A problem that is about who reaches a device or which addresses are in use doesn't explain a
// port going down or a sensor reading on that device, so those alerts keep their own line.
const UNRELATED_KINDS = new Set(['login_failures', 'rogue_dhcp', 'address_stolen', 'ipam_conflict', 'ipam_full'])
const HOUR = 3600_000

/** Whether a device's problem is a likely reason for a group of its alerts, so they are shown under it. */
function explains(p: Problem | undefined, g: AlertGroup): p is Problem {
  if (!p || UNRELATED_KINDS.has(p.kind) || RANK[g.severity] < RANK[p.severity]) return false
  // Alerts that were already there well before the problem began have another cause.
  const began = Date.parse(p.opened_at ?? p.last_seen)
  return !(Date.parse(g.since) < began - HOUR)
}

/** How many lines the list shows, and how many of them someone has already acknowledged. */
export function attentionCounts(problems: Problem[], alerts: Alert[]): { all: number; handled: number } {
  const order = [...problems].sort((a, b) => RANK[a.severity] - RANK[b.severity])
  const home = new Map<string, Problem>()
  for (const p of order) if (p.device_id && !home.has(p.device_id)) home.set(p.device_id, p)
  const loose = groupAlerts(alerts).filter(g => !explains(home.get(g.deviceId), g))
  return { all: problems.length + loose.length, handled: problems.filter(p => p.acked_at).length + loose.filter(g => g.alerts.every(a => a.acked_at)).length }
}

// One list of what's wrong: problems NOCOne worked out, and alerts, with the most urgent first.
// On the alerts page, acknowledging something keeps it where it is, because it's still wrong until it
// clears or is closed. A dashboard asks for only what nobody has taken on yet.
export function AttentionList({ problems, alerts, canAck, limit, openOnly }: { problems: Problem[]; alerts: Alert[]; canAck: boolean; limit?: number; openOnly?: boolean }) {
  const groups = groupAlerts(alerts)
  const onProblemDevice = new Map<string, Problem>()
  for (const p of [...problems].sort((a, b) => RANK[a.severity] - RANK[b.severity])) {
    if (p.device_id && !onProblemDevice.has(p.device_id)) onProblemDevice.set(p.device_id, p)
  }
  const relatedTo = new Map<string, AlertGroup[]>()
  const loose: AlertGroup[] = []
  for (const g of groups) {
    const home = onProblemDevice.get(g.deviceId)
    // Under its device's problem when that problem is a likely reason for it. More urgent than the
    // problem, older than it, or about something else, it needs its own line.
    if (explains(home, g)) relatedTo.set(home.id, [...(relatedTo.get(home.id) ?? []), g])
    else loose.push(g)
  }
  // Something is taken on once it is acknowledged: a problem by itself, a group once every alert in it is.
  const handled = (g: AlertGroup) => g.alerts.every(item => item.acked_at)
  const listed = openOnly ? problems.filter(p => !p.acked_at) : problems
  const listedLoose = openOnly ? loose.filter(g => !handled(g)) : loose
  const items = [
    ...listed.map(p => ({ key: `p-${p.id}`, rank: RANK[p.severity], at: p.opened_at ?? p.last_seen, node: <ProblemRow key={`p-${p.id}`} problem={p} related={relatedTo.get(p.id) ?? []} canAck={canAck} /> })),
    ...listedLoose.map(g => ({ key: g.key, rank: RANK[g.severity], at: g.since, node: <GroupRow key={g.key} group={g} canAck={canAck} /> })),
  ].sort((a, b) => a.rank - b.rank || b.at.localeCompare(a.at))
  const shown = limit ? items.slice(0, limit) : items
  return <ul className="attention-list">{shown.map(item => item.node)}</ul>
}
