import { History } from 'lucide-react'
import { Link } from 'react-router-dom'
import { historyPath } from '../charts/history'
import type { Entity } from '../lib/types'

/** Where one reading's history is drawn, on a page of its own: a fan, a processor, a power supply, a sensor. */
export function readingHistoryPath(deviceId: string, reading: Pick<Entity, 'id' | 'name' | 'unit'>): string {
  const percent = reading.unit === '%'
  return historyPath(reading.name, { src: `/devices/${deviceId}/metrics?kind=entities&ids=${reading.id}`, unit: 'value', suffix: reading.unit, fit: !percent, yMax: percent ? 100 : undefined })
}

/** The link to one reading's whole history. */
export function ReadingHistory({ deviceId, reading }: { deviceId: string; reading: Entity }) {
  if (reading.value == null) return null
  return (
    <Link className="chart-history" to={readingHistoryPath(deviceId, reading)} title={`Open ${reading.name} with its whole history`}>
      <History size={13} aria-hidden="true" /> History
    </Link>
  )
}
