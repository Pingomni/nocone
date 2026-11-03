import { useQuery } from '@tanstack/react-query'
import { useState } from 'react'
import { FlowDiagram } from './FlowDiagram'
import { Card } from './ui'
import { api } from '../lib/api'
import { count } from '../lib/format'
import type { FlowTalker } from '../lib/types'

const PROTOCOLS: Record<number, string> = { 1: 'ICMP', 6: 'TCP', 17: 'UDP', 47: 'GRE', 50: 'ESP', 58: 'ICMPv6', 89: 'OSPF' }
const DEFAULT_HOURS = 24
const RANGES = [[1, 'Last hour'], [6, 'Last 6 hours'], [24, 'Last day'], [168, 'Last 7 days']] as const

function size(bytes: number): string {
  const units = ['B', 'KB', 'MB', 'GB', 'TB', 'PB']
  let value = bytes
  let unit = 0
  while (value >= 1000 && unit < units.length - 1) {
    value /= 1000
    unit++
  }
  return `${value.toFixed(unit === 0 ? 0 : 1)} ${units[unit]}`
}

// Stays out of the way on devices that aren't sending flows.
export function TopTalkers({ deviceId, showEmpty }: { deviceId?: string; showEmpty?: boolean }) {
  const [hours, setHours] = useState<number>(DEFAULT_HOURS)
  const flows = useQuery({ queryKey: ['flows', deviceId, hours], queryFn: () => api.get<FlowTalker[]>(`${deviceId ? `/devices/${deviceId}` : ''}/flows?hours=${hours}`), refetchInterval: 60_000 })
  if (!showEmpty && hours === DEFAULT_HOURS && !flows.data?.length && !flows.isError) return null
  return (
    <Card className="s12" title={deviceId ? 'Top talkers' : 'Top talkers across all devices'} note={deviceId ? undefined : 'A flow crossing several devices counts once for each.'} action={
      <select className="input compact" aria-label="Time range" value={hours} onChange={e => setHours(Number(e.target.value))}>
        {RANGES.map(([value, label]) => <option key={value} value={value}>{label}</option>)}
      </select>
    }>
      {flows.isError && <div className="notice" role="alert">{flows.error.message}</div>}
      {flows.data?.length === 0 && <p className="dim">No flows in this time range.</p>}
      {!!flows.data?.length && <FlowDiagram flows={flows.data} size={size} />}
      {!!flows.data?.length && (
        <div className="tbl">
          <table>
            <thead><tr><th>Source</th><th>Destination</th><th>Protocol</th><th className="num">Port</th><th className="num">Data</th><th className="num">Packets</th></tr></thead>
            <tbody>
              {flows.data.map(f => (
                <tr key={`${f.src}-${f.dst}-${f.protocol}-${f.dst_port}`}>
                  {f.src === 'other' ? <td colSpan={4}>Everything else</td> : <>
                    <td className="mono">{f.src}</td>
                    <td className="mono">{f.dst}</td>
                    <td>{PROTOCOLS[f.protocol] ?? f.protocol}</td>
                    <td className="num">{f.dst_port || '–'}</td>
                  </>}
                  <td className="num">{size(f.bytes)}</td>
                  <td className="num">{count(f.packets)}</td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}
    </Card>
  )
}
