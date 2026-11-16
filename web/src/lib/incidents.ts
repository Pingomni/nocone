import type { QueryClient } from '@tanstack/react-query'

// Acknowledging a problem acknowledges the alerts shown under it, and the other way round, so both
// lists are read again after either.
export function refreshIncidents(queryClient: QueryClient) {
  return queryClient.invalidateQueries({ predicate: q => ['problems', 'problem', 'alerts', 'alerts-open', 'device-alerts'].includes(String(q.queryKey[0])) })
}
