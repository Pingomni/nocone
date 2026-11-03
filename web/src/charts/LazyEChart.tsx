import { lazy, Suspense } from 'react'
import type { EChartProps } from './EChart'

const Loaded = lazy(() => import('./EChart'))

// ECharts is large, so it's only downloaded by pages that draw one.
export function EChart(props: EChartProps) {
  return (
    <Suspense fallback={<div style={{ height: props.height ?? '100%' }} role="status" aria-label="Loading chart" />}>
      <Loaded {...props} />
    </Suspense>
  )
}
