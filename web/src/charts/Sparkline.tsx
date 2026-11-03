import { useContext, useEffect, useRef } from 'react'
import uPlot from 'uplot'
import type { RangeResult } from '../lib/types'
import { ThemeContext, token } from '../theme'

const COLORS = ['--series-1', '--series-2']

// A small graph with no axes, for seeing the shape of something beside its current value.
export function Sparkline({ data, label, className }: { data: RangeResult | undefined; label: string; className?: string }) {
  const theme = useContext(ThemeContext)
  const host = useRef<HTMLDivElement>(null)
  const series = data?.series
  useEffect(() => {
    const el = host.current
    if (!el || !data || !series?.length || !data.times.length) return
    const plot = new uPlot({
      width: el.clientWidth || 90,
      height: el.clientHeight || 24,
      legend: { show: false },
      cursor: { show: false },
      select: { show: false, left: 0, top: 0, width: 0, height: 0 },
      axes: [{ show: false }, { show: false }],
      scales: { x: { time: true }, y: { auto: true } },
      padding: [2, 1, 2, 1],
      series: [{}, ...series.map((_, i) => {
        const stroke = token(COLORS[i] ?? COLORS[0])
        return { stroke, width: 1.5, fill: i === 0 ? `${stroke}22` : undefined, points: { show: false } }
      })],
    }, [data.times, ...series.map(s => s.values)] as uPlot.AlignedData, el)
    const observer = new ResizeObserver(() => { if (el.clientWidth && el.clientHeight) plot.setSize({ width: el.clientWidth, height: el.clientHeight }) })
    observer.observe(el)
    return () => {
      observer.disconnect()
      plot.destroy()
    }
  }, [data, series, theme])
  return <div className={className ?? 'sparkline'} ref={host} role="img" aria-label={label} />
}
