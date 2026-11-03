import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { useState } from 'react'
import { api } from '../lib/api'
import type { Entity } from '../lib/types'
import { valueText } from './health'

const KINDS = ['sensor', 'processor', 'memory', 'storage', 'power', 'load']

function LimitRow({ deviceId, entity }: { deviceId: string; entity: Entity }) {
  const queryClient = useQueryClient()
  const [low, setLow] = useState(entity.limit_low == null ? '' : String(entity.limit_low))
  const [high, setHigh] = useState(entity.limit_high == null ? '' : String(entity.limit_high))
  const [ignored, setIgnored] = useState(entity.ignored)
  const number = (text: string) => (text.trim() === '' ? null : Number(text))
  const changed = number(low) !== entity.limit_low || number(high) !== entity.limit_high || ignored !== entity.ignored
  const save = useMutation({
    mutationFn: () => api.put(`/devices/${deviceId}/entities/${entity.id}/limits`, { limit_low: number(low), limit_high: number(high), ignored }),
    onSuccess: () => queryClient.invalidateQueries({ queryKey: ['device-entities', deviceId] }),
  })
  return (
    <tr className={ignored ? 'muted-row' : ''}>
      <td>{entity.name}</td>
      <td className="num nw">{entity.value == null ? '–' : valueText(entity.value, entity.unit)}</td>
      <td><input className="input compact limit-input" type="number" step="any" aria-label={`Low limit for ${entity.name}`} value={low} onChange={e => setLow(e.target.value)} /></td>
      <td><input className="input compact limit-input" type="number" step="any" aria-label={`High limit for ${entity.name}`} value={high} onChange={e => setHigh(e.target.value)} /></td>
      <td><label className="check"><input type="checkbox" checked={!ignored} onChange={e => setIgnored(!e.target.checked)} /> Alerts on</label></td>
      <td className="nw">
        <button type="button" className="btn small" disabled={!changed || save.isPending} onClick={() => save.mutate()}>Save</button>
        {save.isError && <span className="notice" role="alert"> {save.error.message}</span>}
      </td>
    </tr>
  )
}

// Limits someone chooses for a reading, which the "Reading outside its limits" checker watches.
export function ReadingLimits({ deviceId }: { deviceId: string }) {
  const entities = useQuery({ queryKey: ['device-entities', deviceId], queryFn: () => api.get<Entity[]>(`/devices/${deviceId}/entities`) })
  const readings = (entities.data ?? []).filter(e => KINDS.includes(e.kind) && e.value != null)
  if (!readings.length) return null
  return (
    <section className="panel" style={{ marginTop: 14 }}>
      <h2 className="panel-title">Reading limits</h2>
      <p className="dim">A reading outside its limits raises an alert. Empty means no limit.</p>
      <div className="tbl"><table>
        <thead><tr><th>Reading</th><th className="num">Now</th><th>Low</th><th>High</th><th /><th /></tr></thead>
        <tbody>{readings.map(e => <LimitRow key={e.id} deviceId={deviceId} entity={e} />)}</tbody>
      </table></div>
    </section>
  )
}
