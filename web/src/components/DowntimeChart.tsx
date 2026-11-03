import { useCallback } from 'react'
import { EChart } from '../charts/LazyEChart'
import type { token } from '../theme'

const MAX_DEVICES = 10

function duration(minutes: number): string {
  if (minutes < 60) return `${Math.round(minutes)} min`
  if (minutes < 2880) return `${(minutes / 60).toFixed(1)} h`
  return `${(minutes / 1440).toFixed(1)} days`
}

// A bar of 99.9% next to one of 99.5% would look the same, so this shows the time lost instead.
export function DowntimeChart({ rows, days }: { rows: string[][]; days: number }) {
  const worst = rows
    .map(row => ({ name: row[0], minutes: ((100 - Number(row[2])) / 100) * days * 1440 }))
    .filter(d => Number.isFinite(d.minutes) && d.minutes >= 1)
    .sort((a, b) => b.minutes - a.minutes)
    .slice(0, MAX_DEVICES)
  const key = worst.map(d => `${d.name}:${d.minutes}`).join()
  const option = useCallback((t: typeof token) => ({
    grid: { left: 0, right: 70, top: 0, bottom: 0, containLabel: true },
    tooltip: { formatter: (item: { name: string; value: number }) => `${item.name.replace(/[&<>"']/g, c => `&#${c.charCodeAt(0)};`)}<br>${duration(item.value)} down` },
    xAxis: { type: 'value', show: false },
    yAxis: {
      type: 'category',
      inverse: true,
      data: worst.map(d => d.name),
      axisLine: { show: false },
      axisTick: { show: false },
      axisLabel: { color: t('--ink'), width: 170, overflow: 'truncate' },
    },
    series: [{
      type: 'bar',
      data: worst.map(d => d.minutes),
      barMaxWidth: 14,
      itemStyle: { color: t('--series-1'), borderRadius: [0, 4, 4, 0] },
      label: { show: true, position: 'right', color: t('--ink2'), formatter: (item: { value: number }) => duration(item.value) },
    }],
  }), [key]) // eslint-disable-line
  if (worst.length === 0) return null
  return (
    <div style={{ marginBottom: 16 }}>
      <h3 style={{ margin: '0 0 8px', fontSize: 13 }}>Most time lost</h3>
      <EChart option={option} height={worst.length * 26 + 4} label={`The ${worst.length} devices with the most downtime. The table below has the same numbers.`} />
    </div>
  )
}
