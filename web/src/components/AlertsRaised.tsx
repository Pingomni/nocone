import { useQuery } from '@tanstack/react-query'
import { useCallback, useState, type ReactNode } from 'react'
import { EChart } from '../charts/LazyEChart'
import { History } from 'lucide-react'
import { Link } from 'react-router-dom'
import { historyPath } from '../charts/history'
import { Card } from './ui'
import { api } from '../lib/api'
import type { token } from '../theme'

interface Bucket {
  at: string
  warning: number
  serious: number
  critical: number
}

const LEVELS = [
  { key: 'warning', name: 'Warning', color: '--warning' },
  { key: 'serious', name: 'Serious', color: '--serious' },
  { key: 'critical', name: 'Critical', color: '--critical' },
] as const

const hour = (iso: string) => new Date(iso).toLocaleTimeString([], { hour: '2-digit', minute: '2-digit', hour12: false })

function useHistory() {
  return useQuery({ queryKey: ['alert-history'], queryFn: () => api.get<Bucket[]>('/overview/alert-history'), refetchInterval: 60_000 })
}

function Chart({ data, height }: { data: Bucket[]; height?: number }) {
  const option = useCallback((t: typeof token) => ({
    grid: { left: 28, right: 6, top: 30, bottom: 22 },
    legend: { top: 0, left: 0, itemWidth: 10, itemHeight: 10, textStyle: { color: t('--ink2'), fontSize: 12 } },
    tooltip: { trigger: 'axis', axisPointer: { type: 'shadow' } },
    xAxis: {
      type: 'category',
      data: data.map(b => hour(b.at)),
      axisLine: { lineStyle: { color: t('--base') } },
      axisTick: { show: false },
      axisLabel: { color: t('--axis'), hideOverlap: true },
    },
    yAxis: {
      type: 'value',
      minInterval: 1,
      splitLine: { lineStyle: { color: t('--grid') } },
      axisLabel: { color: t('--axis') },
    },
    series: LEVELS.map((level, i) => ({
      name: level.name,
      type: 'bar',
      stack: 'alerts',
      barMaxWidth: 26,
      data: data.map(b => b[level.key]),
      itemStyle: {
        color: t(level.color),
        borderColor: t('--surface'),
        borderWidth: 1,
        borderRadius: i === LEVELS.length - 1 ? [4, 4, 0, 0] : 0,
      },
    })),
  }), [data])
  return <EChart option={option} height={height} label="Alerts raised over the last 24 hours, by severity. Use the Table button for the numbers." />
}

function Numbers({ data }: { data: Bucket[] }) {
  return (
    <div className="tbl">
      <table>
        <thead><tr><th>From</th>{LEVELS.map(l => <th key={l.key} className="num">{l.name}</th>)}</tr></thead>
        <tbody>{data.map(b => <tr key={b.at}><td>{hour(b.at)}</td>{LEVELS.map(l => <td key={l.key} className="num">{b[l.key]}</td>)}</tr>)}</tbody>
      </table>
    </div>
  )
}

export const alertsRaisedHistory = historyPath('Alerts raised', { src: '/overview/alerts-raised', unit: 'number' })

export function AlertsRaisedHistoryLink() {
  return <Link className="chart-history" to={alertsRaisedHistory} title="Open with its whole history"><History size={13} aria-hidden="true" /> History</Link>
}

export function AlertsRaisedBody({ showTable = false, height }: { showTable?: boolean; height?: number }): ReactNode {
  const history = useHistory()
  if (history.isError) return <div className="notice" role="alert">{history.error.message}</div>
  if (!history.data) return <p role="status" className="loading">Loading…</p>
  return showTable ? <Numbers data={history.data} /> : <Chart data={history.data} height={height} />
}

export function AlertsRaised({ className = 's4' }: { className?: string }) {
  const [table, setTable] = useState(false)
  return (
    <Card className={className} title="Alerts raised" note="Last 24 hours" action={<button className="btn small" aria-pressed={table} onClick={() => setTable(!table)}>{table ? 'Chart' : 'Table'}</button>}>
      <div className={table ? undefined : 'chart'}><AlertsRaisedBody showTable={table} /></div>
    </Card>
  )
}
