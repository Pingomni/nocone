import { useQuery } from '@tanstack/react-query'
import { Users } from 'lucide-react'
import { Link } from 'react-router-dom'
import { api } from '../lib/api'
import { terms } from '../lib/profile'

interface Affected { id: string; name: string; why: string[] }

/** Which customers or projects a device, or one of its ports, belongs to. Says nothing when none. */
export function Affects({ deviceId, portId }: { deviceId: string; portId?: string }) {
  const query = portId ? `device=${deviceId}&port=${portId}` : `device=${deviceId}`
  const affected = useQuery({ queryKey: ['affected', deviceId, portId ?? ''], enabled: !!deviceId, staleTime: 60_000, retry: false, queryFn: () => api.get<Affected[]>(`/ipam/affected?${query}`) })
  const list = affected.data ?? []
  if (list.length === 0) return null
  const shown = list.slice(0, 5)
  return (
    <span className="affects">
      <Users size={13} aria-hidden="true" />
      <span>Affects {shown.map((a, i) => <span key={a.id}>{i > 0 && ', '}<Link to={`/ipam/clients/${a.id}`}>{a.name}</Link></span>)}
        {list.length > shown.length && ` and ${list.length - shown.length} more ${(list.length - shown.length === 1 ? terms().one : terms().many).toLowerCase()}`}</span>
    </span>
  )
}
