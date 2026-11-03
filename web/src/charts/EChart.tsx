import { BarChart, HeatmapChart, SankeyChart } from 'echarts/charts'
import { GridComponent, LegendComponent, TooltipComponent, VisualMapComponent } from 'echarts/components'
import * as echarts from 'echarts/core'
import { CanvasRenderer } from 'echarts/renderers'
import { useContext, useEffect, useRef } from 'react'
import { ThemeContext, token } from '../theme'

// Only what's used, so that the rest of ECharts stays out of the download.
echarts.use([BarChart, HeatmapChart, SankeyChart, GridComponent, LegendComponent, TooltipComponent, VisualMapComponent, CanvasRenderer])

export type ChartOption = echarts.EChartsCoreOption

export interface EChartProps {
  /** Built again whenever the theme changes, so that colors come from the current tokens. */
  option: (t: typeof token) => ChartOption
  label: string
  /** Pixels, or leave it out to fill the parent. */
  height?: number
  onSelect?: (dataIndex: number) => void
}

// Shared look, matching the time-series graphs: quiet axes and a tooltip in the page's own colors.
function base(t: typeof token): ChartOption {
  return {
    animation: false,
    textStyle: { fontFamily: 'inherit', color: t('--ink2'), fontSize: 11 },
    tooltip: {
      backgroundColor: t('--surface'),
      borderColor: t('--grid'),
      textStyle: { color: t('--ink'), fontSize: 12 },
      confine: true,
    },
  }
}

export default function EChart({ option, label, height, onSelect }: EChartProps) {
  const theme = useContext(ThemeContext)
  const box = useRef<HTMLDivElement>(null)
  const chart = useRef<echarts.ECharts | null>(null)
  const select = useRef(onSelect)
  useEffect(() => { select.current = onSelect })

  useEffect(() => {
    if (!box.current) return
    const instance = echarts.init(box.current, undefined, { renderer: 'canvas' })
    chart.current = instance
    instance.on('click', event => {
      if (event.dataIndex != null) select.current?.(event.dataIndex)
    })
    const observer = new ResizeObserver(() => instance.resize())
    observer.observe(box.current)
    return () => {
      observer.disconnect()
      instance.dispose()
      chart.current = null
    }
  }, [])

  useEffect(() => {
    chart.current?.setOption({ ...base(token), ...option(token) }, { notMerge: true })
  }, [option, theme])

  return <div ref={box} role="img" aria-label={label} style={{ width: '100%', height: height ?? '100%', minHeight: 0 }} />
}
