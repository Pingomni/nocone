// The months that can be reported on: the one in progress and the eleven before it.
export function reportMonths(now = new Date()) {
  return Array.from({ length: 12 }, (_, i) => {
    const d = new Date(now.getFullYear(), now.getMonth() - i, 1)
    return { value: `${d.getFullYear()}-${String(d.getMonth() + 1).padStart(2, '0')}`, label: d.toLocaleDateString(undefined, { month: 'long', year: 'numeric' }) + (i === 0 ? ' (so far)' : '') }
  })
}

// Where the report for a month is served. Scope is "", "device:<id>" or "group:<id>".
export function monthlyReportLink(month: string, scope: string, download = false) {
  const q = new URLSearchParams({ month, tz: Intl.DateTimeFormat().resolvedOptions().timeZone })
  const [kind, id] = scope.split(':')
  if (id) q.set(kind, id)
  if (download) q.set('download', '1')
  return `/api/v1/reports/monthly?${q}`
}
