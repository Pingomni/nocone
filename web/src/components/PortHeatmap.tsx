import { useCallback, useEffect, useState } from 'react'
import { EChart } from '../charts/LazyEChart'
import { Card } from './ui'
import { bits } from '../lib/format'
import { isPhysical } from '../lib/ports'
import type { Port } from '../lib/types'
import type { token } from '../theme'

const portUse = (p: Port) => (p.speed_bps > 0 ? Math.min((Math.max(p.in_bps, p.out_bps) / p.speed_bps) * 100, 100) : null)
const ROW_HEIGHT = 30

function useColumns() {
  const narrow = () => window.matchMedia('(max-width: 700px)').matches
  const [columns, setColumns] = useState(narrow() ? 12 : 24)
  useEffect(() => {
    const media = window.matchMedia('(max-width: 700px)')
    const change = () => setColumns(media.matches ? 12 : 24)
    media.addEventListener('change', change)
    return () => media.removeEventListener('change', change)
  }, [])
  return columns
}

// Every port at a glance, in port order, so that a busy one stands out without reading a table.
// One hue from pale to dark, because this shows how much rather than what kind.
export function PortHeatmap({ ports, onSelect }: { ports: Port[]; onSelect: (id: string) => void }) {
  const columns = useColumns()
  // Only hardware: VLANs, PPP sessions and the like run over these, and would count the same traffic again.
  const physical = ports.filter(isPhysical)
  const ordered = [...(physical.length ? physical : ports)].sort((a, b) => a.if_index - b.if_index)
  const rows = Math.ceil(ordered.length / columns)
  const option = useCallback((t: typeof token) => ({
    grid: { left: 0, right: 0, top: 0, bottom: 34 },
    xAxis: { type: 'category', show: false, data: Array.from({ length: columns }, (_, i) => i) },
    yAxis: { type: 'category', show: false, inverse: true, data: Array.from({ length: rows }, (_, i) => i) },
    visualMap: {
      type: 'continuous',
      min: 0,
      max: 100,
      orient: 'horizontal',
      bottom: 0,
      left: 0,
      itemHeight: 140,
      itemWidth: 10,
      text: ['100%', '0%'],
      calculable: false,
      seriesIndex: 0,
      textStyle: { color: t('--ink2') },
      inRange: { color: [t('--track'), t('--series-1'), t('--ink')] },
      outOfRange: { color: t('--neutral') },
    },
    tooltip: {
      formatter: (item: { dataIndex: number }) => {
        const p = ordered[item.dataIndex]
        const percent = portUse(p)
        const text = (s: string) => s.replace(/[&<>"']/g, c => `&#${c.charCodeAt(0)};`)
        return `<strong>${text(p.name || `#${p.if_index}`)}</strong>${p.alias ? `<br>${text(p.alias)}` : ''}<br>${percent == null ? 'Speed unknown' : `${percent.toFixed(1)}% in use`}<br>${bits(p.in_bps)} in, ${bits(p.out_bps)} out`
      },
    },
    series: [{
      type: 'heatmap',
      data: ordered.map((p, i) => [i % columns, Math.floor(i / columns), portUse(p) ?? '-']),
      itemStyle: { borderColor: t('--surface'), borderWidth: 2, borderRadius: 3 },
      emphasis: { itemStyle: { borderColor: t('--ink'), borderWidth: 2 } },
    }],
  }), [ordered.map(p => `${p.id}:${p.in_bps}:${p.out_bps}`).join(), columns, rows]) // eslint-disable-line
  if (ordered.length < 2) return null
  return (
    <Card className="s12" title="Port use" note={physical.length ? `${ordered.length} physical ports` : `${ordered.length} ports`}>
      <EChart
        option={option}
        height={rows * ROW_HEIGHT + 34}
        label={`Use of ${ordered.length} ports. The Ports table below has the same numbers.`}
        onSelect={index => onSelect(ordered[index].id)}
      />
    </Card>
  )
}
