import { useContext, useEffect, useRef } from 'react'
import uPlot from 'uplot'
import type { RangeResult } from '../lib/types'
import { ThemeContext, token } from '../theme'

// A small line with no axes, for seeing the shape of something beside its current value.
export function Sparkline({ data, color = '--series-1', label }: { data: RangeResult | undefined; color?: string; label: string }) {
  const theme = useContext(ThemeContext)
  const host = useRef<HTMLDivElement>(null)
  const values = data?.series[0]?.values
  useEffect(() => {
    const el = host.current
    if (!el || !data || !values?.length) return
    const stroke = token(color)
    const plot = new uPlot({
      width: el.clientWidth || 90,
      height: el.clientHeight || 24,
      legend: { show: false },
      cursor: { show: false },
      select: { show: false, left: 0, top: 0, width: 0, height: 0 },
      axes: [{ show: false }, { show: false }],
      scales: { x: { time: true }, y: { auto: true } },
      padding: [2, 1, 2, 1],
      series: [{}, { stroke, width: 1.5, fill: `${stroke}22`, points: { show: false } }],
    }, [data.times, values] as uPlot.AlignedData, el)
    return () => plot.destroy()
  }, [data, values, theme, color])
  return <div className="sparkline" ref={host} role="img" aria-label={label} />
}
