import { History } from 'lucide-react'
import { historyPath } from '../charts/history'
import { useQuery } from '@tanstack/react-query'
import { useMemo, useState } from 'react'
import { Link } from 'react-router-dom'
import { Sparkline } from '../charts/Sparkline'
import { api } from '../lib/api'
import { bits } from '../lib/format'
import { isPhysical, packetRate, portPath } from '../lib/ports'
import type { Port } from '../lib/types'

interface PortGraphs {
  times: number[]
  ports: Record<string, { in: (number | null)[]; out: (number | null)[] }>
}

const percent = (v: number) => `${v.toFixed(v >= 10 || v === 0 ? 0 : 1)}%`
const perSecond = (v: number) => `${v.toFixed(v >= 10 || v === 0 ? 0 : 2)}/s`

const GRAPHS: { key: string; label: string; metric: string; fmt: (v: number) => string }[] = [
  { key: 'traffic', label: 'Traffic', metric: 'traffic', fmt: bits },
  { key: 'percent', label: 'Use', metric: 'traffic', fmt: percent },
  { key: 'unicast', label: 'Unicast packets', metric: 'unicast', fmt: packetRate },
  { key: 'nonunicast', label: 'Multicast and broadcast', metric: 'nonunicast', fmt: packetRate },
  { key: 'errors', label: 'Errors', metric: 'errors', fmt: perSecond },
  { key: 'discards', label: 'Discards', metric: 'discards', fmt: perSecond },
]
const RANGES = [['6h', '6 hours'], ['24h', 'Day'], ['7d', 'Week'], ['30d', 'Month']]
const PAGE = 48

const lastKnown = (values: (number | null)[] | undefined) => {
  if (values) for (let i = values.length - 1; i >= 0; i--) if (values[i] != null) return values[i] as number
  return null
}

// One small graph for each port, on the page or larger. In is above zero and out below it.
export function PortGraphGrid({ deviceId, ports, mini }: { deviceId: string; ports: Port[]; mini: boolean }) {
  const [graph, setGraph] = useState('traffic')
  const [range, setRange] = useState('24h')
  const [physicalOnly, setPhysicalOnly] = useState(true)
  const [limit, setLimit] = useState(PAGE)
  const chosen = GRAPHS.find(g => g.key === graph) ?? GRAPHS[0]
  const data = useQuery({
    queryKey: ['port-graph-grid', deviceId, chosen.metric, range],
    queryFn: () => api.get<PortGraphs>(`/devices/${deviceId}/ports/graphs?range=${range}&metric=${chosen.metric}`),
    refetchInterval: 120_000,
    placeholderData: previous => previous,
  })
  const shown = useMemo(() => {
    const list = [...ports].sort((a, b) => a.if_index - b.if_index)
    return physicalOnly && list.some(isPhysical) ? list.filter(isPhysical) : list
  }, [ports, physicalOnly])
  const toShown = (port: Port, values: (number | null)[] | undefined) => {
    if (!values) return []
    if (graph !== 'percent') return values
    return port.speed_bps > 0 ? values.map(v => (v == null ? null : (v / port.speed_bps) * 100)) : []
  }
  return (
    <section className="panel">
      <div className="filter-bar">
        <select className="btn" aria-label="Graph" value={graph} onChange={e => setGraph(e.target.value)}>
          {GRAPHS.map(g => <option key={g.key} value={g.key}>{g.label}</option>)}
        </select>
        <div className="segmented" role="group" aria-label="Period">
          {RANGES.map(([key, label]) => <button type="button" key={key} aria-pressed={range === key} onClick={() => setRange(key)}>{label}</button>)}
        </div>
        <label className="check"><input type="checkbox" checked={physicalOnly} onChange={e => setPhysicalOnly(e.target.checked)} /> Physical ports only</label>
      </div>
      {data.isError && <div className="notice" role="alert">{data.error.message}</div>}
      <div className={`port-graph-grid${mini ? ' mini' : ''}`}>
        {shown.slice(0, limit).map(port => {
          const series = data.data?.ports[port.id]
          const inValues = toShown(port, series?.in)
          const outValues = toShown(port, series?.out)
          const hasData = inValues.some(v => v != null) || outValues.some(v => v != null)
          const now = [lastKnown(inValues), lastKnown(outValues)]
          return (
            <div key={port.id} className="port-graph-cell">
            <Link className="port-graph" to={portPath(deviceId, port.id)} title={port.alias || port.name}>
              <span className="port-graph-name mono">{port.name || `#${port.if_index}`}</span>
              {!mini && port.alias && <span className="port-graph-alias">{port.alias}</span>}
              {hasData && data.data
                ? <Sparkline
                    className="port-graph-spark"
                    label={`${chosen.label} on ${port.name}`}
                    data={{ times: data.data.times, series: [{ name: 'In', values: inValues }, { name: 'Out', values: outValues.map(v => (v == null ? null : -v)) }] }}
                  />
                : <span className="port-graph-spark port-graph-empty">{data.isPending ? 'Loading…' : 'No data'}</span>}
              {!mini && hasData && <span className="port-graph-now">In {now[0] == null ? '–' : chosen.fmt(now[0])}, out {now[1] == null ? '–' : chosen.fmt(now[1])}</span>}
            </Link>
            <Link className="chart-history port-graph-history" to={historyPath(`${chosen.label} on ${port.name}`, { src: `/devices/${deviceId}/metrics?kind=${chosen.key}&port=${port.id}`, mirror: true })} title="Open with its whole history" aria-label={`History of ${chosen.label} on ${port.name}`}><History size={12} aria-hidden="true" /></Link>
            </div>
          )
        })}
      </div>
      {shown.length > limit && <button type="button" className="btn small" style={{ marginTop: 10 }} onClick={() => setLimit(limit + PAGE)}>Show more</button>}
    </section>
  )
}
