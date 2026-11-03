import { useQuery } from '@tanstack/react-query'
import { UPlotChart } from '../charts/UPlotChart'
import { api } from '../lib/api'
import type { RangeResult } from '../lib/types'

// The metric store keeps 30 days by default, so a longer period would only show a shorter one.
const PERIODS = [
  { range: '6h', label: '6 hours' },
  { range: '24h', label: 'Day' },
  { range: '7d', label: 'Week' },
  { range: '30d', label: 'Month' },
]

const COLORS = ['--series-1', '--series-2', '--series-3', '--series-4', '--series-5']

function summary(values: (number | null)[]) {
  const known = values.filter((v): v is number => v != null)
  if (known.length === 0) return null
  return { now: known[known.length - 1], avg: known.reduce((sum, v) => sum + v, 0) / known.length, max: Math.max(...known) }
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
}

function Cell({ period, path, fmt, yMax, fit, area, title }: RowProps & { period: (typeof PERIODS)[number] }) {
  const separator = path.includes('?') ? '&' : '?'
  const graph = useQuery({
    queryKey: ['period-graph', path, period.range],
    queryFn: () => api.get<RangeResult>(`${path}${separator}range=${period.range}`),
    refetchInterval: 120_000,
    placeholderData: previous => previous,
  })
  const series = graph.data?.series ?? []
  return (
    <div className="period-cell">
      <h3>{period.label}</h3>
      <div className="chart period-chart"><UPlotChart data={graph.data} colors={COLORS} fmt={fmt} yMax={yMax} fit={fit} area={area} label={`${title}, ${period.label}`} bare /></div>
      {graph.isError && <p className="dim">Couldn't load this graph.</p>}
      {series.length > 0 && (
        <table className="period-stats">
          <thead><tr><th><span className="sr-only">Series</span></th><th className="num">Now</th><th className="num">Avg</th><th className="num">Max</th></tr></thead>
          <tbody>
            {series.map((s, i) => {
              const stats = summary(s.values)
              return (
                <tr key={s.name}>
                  <th scope="row"><i style={{ background: `var(${COLORS[i] ?? COLORS[0]})` }} /><span title={s.name}>{s.name}</span></th>
                  <td className="num">{stats ? fmt(stats.now) : '–'}</td>
                  <td className="num">{stats ? fmt(stats.avg) : '–'}</td>
                  <td className="num">{stats ? fmt(stats.max) : '–'}</td>
                </tr>
              )
            })}
          </tbody>
        </table>
      )}
    </div>
  )
}

// One measure across four periods, so a slow trend and a recent spike can be seen side by side.
export function PeriodRow(props: RowProps) {
  return (
    <section className="period-row">
      <h2>{props.title}{props.note && <small>{props.note}</small>}</h2>
      <div className="period-grid">
        {PERIODS.map(period => <Cell key={period.range} {...props} period={period} />)}
      </div>
    </section>
  )
}
