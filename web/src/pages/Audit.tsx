import { useInfiniteQuery } from '@tanstack/react-query'
import { usePageTitle } from '../components/ui'
import { api } from '../lib/api'
import type { AuditEntry } from '../lib/types'

const ACTIONS: Record<string, string> = {
  'auth.login': 'Signed in',
  'auth.login_failed': 'Sign-in failed',
  'auth.logout': 'Signed out',
  'user.create': 'Created user',
  'user.update': 'Changed user',
  'user.password_change': 'Changed own password',
  'user.password_reset': 'Reset password',
  'user.2fa_enable': 'Turned on two-factor',
  'user.2fa_disable': 'Turned off two-factor',
  'user.2fa_reset': 'Reset two-factor',
  'device.create': 'Added device',
  'device.update': 'Changed device',
  'device.delete': 'Deleted device',
  'device.maintenance': 'Set maintenance',
  'discovery.start': 'Started discovery',
  'token.create': 'Created API token',
  'token.revoke': 'Revoked API token',
  'group.save': 'Changed device group',
  'group.delete': 'Deleted device group',
  'user.scope': 'Changed device access',
  'check.create': 'Added service check',
  'check.delete': 'Deleted service check',
  'alert.ack': 'Acknowledged alert',
  'alert_rule.create': 'Created alert rule',
  'alert_rule.update': 'Changed alert rule',
  'alert_rule.delete': 'Deleted alert rule',
  'installation.update': 'Started an update of this installation',
  'channel.create': 'Added a contact',
  'channel.update': 'Changed a contact',
  'channel.delete': 'Deleted a contact',
}

function details(entry: AuditEntry): string {
  return Object.entries(entry.detail ?? {}).map(([key, value]) => `${key.replaceAll('_', ' ')}: ${String(value)}`).join(', ')
}

export function Audit() {
  usePageTitle('Audit log')
  const audit = useInfiniteQuery({
    queryKey: ['audit'],
    initialPageParam: 0,
    queryFn: ({ pageParam }) => api.get<AuditEntry[]>(`/audit?before=${pageParam}`),
    getNextPageParam: last => (last.length === 100 ? last[last.length - 1].id : undefined),
  })
  const entries = audit.data?.pages.flat() ?? []
  return (
    <>
      <div className="head"><h1>Audit log<span className="sub">Every sign-in and change. Records can't be edited or deleted.</span></h1></div>
      <section className="card">
        {audit.isPending && <p role="status" className="loading">Loading…</p>}
        {audit.isError && <div className="notice" role="alert">{audit.error.message}</div>}
        {audit.isSuccess && entries.length === 0 && <p className="dim">Nothing recorded yet.</p>}
        {entries.length > 0 && (
          <div className="tbl">
            <table>
              <thead><tr><th>When</th><th>Who</th><th>Action</th><th>Target</th><th>Address</th><th>Details</th></tr></thead>
              <tbody>
                {entries.map(e => (
                  <tr key={e.id}>
                    <td className="nw">{new Date(e.at).toLocaleString()}</td>
                    <td className="nw">{e.actor_name || '–'}</td>
                    <td className="nw">{ACTIONS[e.action] ?? e.action}</td>
                    <td>{e.target || '–'}</td>
                    <td className="mono nw">{e.ip || '–'}</td>
                    <td className="dim">{details(e)}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        )}
        {audit.hasNextPage && <div style={{ marginTop: 12 }}><button className="btn" disabled={audit.isFetchingNextPage} onClick={() => audit.fetchNextPage()}>Load older</button></div>}
      </section>
    </>
  )
}
