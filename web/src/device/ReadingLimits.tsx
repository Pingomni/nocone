import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { useState } from 'react'
import { Status } from '../components/ui'
import { api } from '../lib/api'
import type { Entity } from '../lib/types'
import { valueText } from './health'

const KINDS = ['sensor', 'processor', 'memory', 'storage', 'power', 'load']
export const EVENT_STATUS: Record<string, { kind: 'good' | 'warning' | 'critical' | 'off'; label: string }> = {
  ok: { kind: 'good', label: 'OK' }, warning: { kind: 'warning', label: 'Warning' }, alert: { kind: 'critical', label: 'Alert' }, ignore: { kind: 'off', label: 'Ignored' },
}

const shown = (v: number | null | undefined) => (v == null ? '' : String(Math.round(v * 100) / 100))

function LimitRow({ deviceId, entity }: { deviceId: string; entity: Entity }) {
  const queryClient = useQueryClient()
  const [low, setLow] = useState(shown(entity.limit_low))
  const [warnLow, setWarnLow] = useState(shown(entity.limit_warn_low))
  const [warnHigh, setWarnHigh] = useState(shown(entity.limit_warn_high))
  const [high, setHigh] = useState(shown(entity.limit_high))
  const [auto, setAuto] = useState(entity.limits_auto)
  const [ignored, setIgnored] = useState(entity.ignored)
  const number = (text: string) => (text.trim() === '' ? null : Number(text))
  const changed = low !== shown(entity.limit_low) || warnLow !== shown(entity.limit_warn_low) || warnHigh !== shown(entity.limit_warn_high) || high !== shown(entity.limit_high) || auto !== entity.limits_auto || ignored !== entity.ignored
  const save = useMutation({
    mutationFn: () => api.put(`/devices/${deviceId}/entities/${entity.id}/limits`, { limit_low: number(low), limit_warn_low: number(warnLow), limit_warn_high: number(warnHigh), limit_high: number(high), limits_auto: auto, ignored }),
    onSuccess: () => queryClient.invalidateQueries({ queryKey: ['device-entities', deviceId] }),
  })
  const box = (label: string, value: string, set: (v: string) => void, calculated: number | null | undefined) => (
    <td><input className="input compact limit-input" type="number" step="any" aria-label={`${label} for ${entity.name}`} placeholder={auto ? shown(calculated) : ''} value={value} onChange={e => set(e.target.value)} /></td>
  )
  const status = EVENT_STATUS[entity.event]
  return (
    <tr className={ignored ? 'muted-row' : ''}>
      <td>{entity.name}</td>
      <td className="dim">{entity.class}</td>
      <td className="num nw">{entity.value == null ? '–' : valueText(entity.value, entity.unit)}</td>
      <td>{status && <Status kind={status.kind}>{status.label}</Status>}</td>
      {box('Low limit', low, setLow, entity.limits?.low)}
      {box('Low warning', warnLow, setWarnLow, entity.limits?.warn_low)}
      {box('High warning', warnHigh, setWarnHigh, entity.limits?.warn_high)}
      {box('High limit', high, setHigh, entity.limits?.high)}
      <td><input type="checkbox" aria-label={`Calculate limits for ${entity.name}`} checked={auto} onChange={e => setAuto(e.target.checked)} /></td>
      <td><input type="checkbox" aria-label={`Alerts for ${entity.name}`} checked={!ignored} onChange={e => setIgnored(!e.target.checked)} /></td>
      <td className="nw">
        <button type="button" className="btn small" disabled={!changed || save.isPending} onClick={() => save.mutate()}>Save</button>
        {save.isError && <div className="notice" role="alert">{save.error.message}</div>}
      </td>
    </tr>
  )
}

// A device's sensors and other readings, with the limits that apply to each.
export function ReadingLimits({ deviceId }: { deviceId: string }) {
  const entities = useQuery({ queryKey: ['device-entities', deviceId], queryFn: () => api.get<Entity[]>(`/devices/${deviceId}/entities`) })
  const readings = (entities.data ?? []).filter(e => KINDS.includes(e.kind) && e.value != null).sort((a, b) => a.kind.localeCompare(b.kind) || a.class.localeCompare(b.class) || a.name.localeCompare(b.name))
  if (!readings.length) return null
  return (
    <section className="panel" style={{ marginTop: 14 }}>
      <h2 className="panel-title">Sensors and limits</h2>
      <p className="dim">Empty boxes use the calculated limit shown in grey, worked out from the first reading. Temperatures never get a limit below 60 °C for a warning and 70 °C for an alert, so equipment first read somewhere cold doesn't alert as it warms up. Anything you enter replaces it.</p>
      <div className="tbl"><table>
        <thead><tr><th>Description</th><th>Class</th><th className="num">Current</th><th>Status</th><th>Low</th><th>Low warn</th><th>High warn</th><th>High</th><th>Auto</th><th>Alerts</th><th /></tr></thead>
        <tbody>{readings.map(e => <LimitRow key={e.id} deviceId={deviceId} entity={e} />)}</tbody>
      </table></div>
    </section>
  )
}
