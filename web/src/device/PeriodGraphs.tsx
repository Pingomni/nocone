import { useQuery } from '@tanstack/react-query'
import { History } from 'lucide-react'
import { Link } from 'react-router-dom'
import { historyPath, type ChartUnit } from '../charts/history'
import { UPlotChart } from '../charts/UPlotChart'
import { api } from '../lib/api'
import type { RangeResult } from '../lib/types'

const PERIODS = [
  { range: '6h', label: '6 hours' },
  { range: '24h', label: 'Day' },
  { range: '7d', label: 'Week' },
  { range: '30d', label: 'Month' },
]

const SHORT_NAMES: Record<string, string> = { Inbound: 'In', Outbound: 'Out' }

const COLORS = ['--series-1', '--series-2', '--series-3', '--series-4', '--series-5']

export function summary(values: (number | null)[]) {
  const known = values.filter((v): v is number => v != null)
  if (known.length === 0) return null
  const sorted = [...known].sort((a, b) => a - b)
  return {
    now: known[known.length - 1],
    avg: known.reduce((sum, v) => sum + v, 0) / known.length,
    max: sorted[sorted.length - 1],
    p95: sorted[Math.min(sorted.length - 1, Math.ceil(sorted.length * 0.95) - 1)],
    sum: known.reduce((sum, v) => sum + v, 0),
  }
}

interface RowProps {
  title: string
  /** A metrics address without its range. */
  path: string
  fmt: (v: number) => string
  yMax?: number
  fit?: boolean
  area?: boolean
  note?: string
  /** What an empty graph means, where no data is a real answer rather than data still to come. */
  emptyText?: string
  /** In above zero and out below it. */
  mirror?: boolean
  /** How its own history page shows values. Worked out from the address if left out. */
  unit?: ChartUnit
  /** The reading's own unit, such as °C. */
  suffix?: string
  /** For traffic in bits per second: shows the 95th percentile and how much data moved, in this format. */
  totals?: (bytes: number) => string
  /** A shorter name for a series under the graphs, where the row's title already says the rest. */
  rename?: (name: string) => string
}

function Cell({ period, path, fmt, yMax, fit, area, title, totals, emptyText, mirror, rename }: RowProps & { period: (typeof PERIODS)[number] }) {
  const separator = path.includes('?') ? '&' : '?'
  const graph = useQuery({
    queryKey: ['period-graph', path, period.range],
    queryFn: () => api.get<RangeResult>(`${path}${separator}range=${period.range}`),
    refetchInterval: 120_000,
    placeholderData: previous => previous,
  })
  const series = graph.data?.series ?? []
  const times = graph.data?.times ?? []
  const stepSeconds = times.length > 1 ? times[1] - times[0] : 0
  const moved = totals && stepSeconds ? series.map(s => ({ name: s.name, bytes: (summary(s.values)?.sum ?? 0) * stepSeconds / 8 })) : []
  return (
    <div className="period-cell">
      <h3>{period.label}</h3>
      <div className="chart period-chart"><UPlotChart data={graph.data} emptyText={emptyText} mirror={mirror} colors={COLORS} fmt={fmt} yMax={yMax} fit={fit} area={area} label={`${title}, ${period.label}`} bare /></div>
      {graph.isError && <p className="dim">Couldn't load this graph.</p>}
      {series.length > 0 && (
        <table className={`period-stats${series.length === 1 ? ' one' : ''}`}>
          <thead><tr><th><span className="sr-only">Series</span></th><th className="num">Now</th><th className="num">Avg</th><th className="num">Max</th>{totals && <th className="num">95th</th>}</tr></thead>
          <tbody>
            {series.map((s, i) => {
              const stats = summary(s.values)
              return (
                <tr key={s.name}>
                  <th scope="row"><i style={{ background: `var(${COLORS[i] ?? COLORS[0]})` }} /><span title={s.name} className={series.length === 1 ? 'sr-only' : undefined}>{SHORT_NAMES[s.name] ?? rename?.(s.name) ?? s.name}</span></th>
                  <td className="num">{stats ? fmt(stats.now) : '–'}</td>
                  <td className="num">{stats ? fmt(stats.avg) : '–'}</td>
                  <td className="num">{stats ? fmt(stats.max) : '–'}</td>
                  {totals && <td className="num">{stats ? fmt(stats.p95) : '–'}</td>}
                </tr>
              )
            })}
          </tbody>
        </table>
      )}
      {moved.length > 0 && totals && <p className="period-total">Total {totals(moved.reduce((sum, m) => sum + m.bytes, 0))} <span>({moved.map(m => `${m.name.toLowerCase()} ${totals(m.bytes)}`).join(', ')})</span></p>}
    </div>
  )
}

// One measure across four periods, so a slow trend and a recent spike can be seen side by side.
export function PeriodRow(props: RowProps) {
  return (
    <section className="period-row">
      <h2>{props.title}{props.note && <small>{props.note}</small>}<Link className="chart-history period-history" to={historyPath(props.title, { src: props.path, unit: props.unit, suffix: props.suffix, mirror: props.mirror, area: props.area, fit: props.fit, yMax: props.yMax })} title="Open with its whole history"><History size={13} aria-hidden="true" /> History</Link></h2>
      <div className="period-grid">
        {PERIODS.map(period => <Cell key={period.range} {...props} period={period} />)}
      </div>
    </section>
  )
}
