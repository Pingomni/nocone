import { ArrowDownUp, Cpu, Network, Radio, Server, Timer } from 'lucide-react'
import { useQuery } from '@tanstack/react-query'
import { StreamingTelemetry } from '../components/StreamingTelemetry'
import { api } from '../lib/api'
import { bits, duration } from '../lib/format'
import type { Device, Entity } from '../lib/types'
import { PeriodRow } from './PeriodGraphs'
import { Subnav, useSubsection } from './Subnav'

const TIMING_NAMES: Record<string, string> = { system_and_ports: 'System and ports', port_details: 'Port details' }

// What each part of the poll took when it last ran. Slower tables are read less often, so these
// aren't all from the same poll and don't add up to one poll's time.
function PollTimings({ deviceId }: { deviceId: string }) {
  const device = useQuery({ queryKey: ['device', deviceId], queryFn: () => api.get<Device>(`/devices/${deviceId}`), refetchInterval: 60_000 })
  const rows = Object.entries(device.data?.poll_timings ?? {}).sort(([, a], [, b]) => b - a)
  const longest = rows[0]?.[1] ?? 0
  if (!rows.length) return null
  return (
    <section className="panel">
      <h2 className="panel-title">Time by table</h2>
      <p className="dim">How long each part took when it last ran. Some tables are read less often than others, so these don't add up to one poll.</p>
      <div className="tbl"><table>
        <thead><tr><th>Part</th><th className="num">Time</th><th /></tr></thead>
        <tbody>
          {rows.map(([name, ms]) => (
            <tr key={name}>
              <td className="mono">{TIMING_NAMES[name] ?? name}</td>
              <td className="num nw">{ms >= 1000 ? `${(ms / 1000).toFixed(2)} s` : `${ms} ms`}</td>
              <td style={{ width: 160 }}><div className="time-bar"><i style={{ width: `${longest ? (ms / longest) * 100 : 0}%` }} /></div></td>
            </tr>
          ))}
        </tbody>
      </table></div>
    </section>
  )
}

const percent = (v: number) => `${v.toFixed(v >= 99.95 || v === 0 ? 0 : 1)}%`
const milliseconds = (v: number) => `${v.toFixed(1)} ms`
const seconds = (v: number) => (v >= 10 ? `${v.toFixed(0)} s` : `${v.toFixed(2)} s`)
const days = (v: number) => duration(v * 86400)

const ITEMS = [
  { key: 'system', label: 'System', icon: Server },
  { key: 'traffic', label: 'Traffic', icon: ArrowDownUp },
  { key: 'processor', label: 'Processor', icon: Cpu },
  { key: 'netstats', label: 'Network stats', icon: Network },
  { key: 'poller', label: 'Polling', icon: Timer },
  { key: 'streaming', label: 'Streaming', icon: Radio },
]

// Each graph pairs a measure's directions, which share a scale.
const NETSTAT_GROUPS = [
  { title: 'IP packets', prefix: 'IP packets', fmt: (v: number) => `${v.toFixed(v >= 10 ? 0 : 1)}/s` },
  { title: 'TCP segments', prefix: 'TCP segments', fmt: (v: number) => `${v.toFixed(v >= 10 ? 0 : 1)}/s` },
  { title: 'TCP connections open', prefix: 'TCP connections', fmt: (v: number) => v.toFixed(0) },
  { title: 'UDP datagrams', prefix: 'UDP datagrams', fmt: (v: number) => `${v.toFixed(v >= 10 ? 0 : 1)}/s` },
  { title: 'ICMP messages', prefix: 'ICMP messages', fmt: (v: number) => `${v.toFixed(v >= 10 ? 0 : 1)}/s` },
  { title: 'SNMP packets', prefix: 'SNMP packets', fmt: (v: number) => `${v.toFixed(v >= 10 ? 0 : 1)}/s` },
]

export function GraphsTab({ deviceId, isAdmin, entities, pingOnly }: { deviceId: string; isAdmin: boolean; entities: Entity[]; pingOnly?: boolean }) {
  const netstats = entities.filter(e => e.kind === 'netstat')
  const items = ITEMS.filter(item => (pingOnly ? item.key === 'system' : item.key !== 'netstats' || netstats.length > 0))
  const [active, open] = useSubsection(items)
  const metric = (kind: string) => `/devices/${deviceId}/metrics?kind=${kind}`
  return (
    <>
      <Subnav label="Graph sections" items={items} active={active} onOpen={open} />
      {active === 'system' && (
        <>
          <PeriodRow title="Availability" path={metric('availability')} fmt={percent} yMax={100} area note="Share of polls answered" />
          {!pingOnly && <PeriodRow title="Uptime" path={metric('uptime')} fmt={days} area note="Starts when this version is installed" />}
          {pingOnly ? (
            <>
              <PeriodRow title="Latency" path={metric('ping')} fmt={milliseconds} />
              <PeriodRow title="Packet loss" path={metric('ping_loss')} fmt={percent} yMax={100} area />
              <PeriodRow title="Jitter" path={metric('ping_jitter')} fmt={milliseconds} note="How much latency varies between pings" />
            </>
          ) : <PeriodRow title="Latency" path={metric('latency')} fmt={milliseconds} />}
        </>
      )}
      {active === 'traffic' && <PeriodRow title="Traffic, all ports" path={metric('traffic')} fmt={bits} area mirror note="Traffic that crosses two devices counts twice" />}
      {active === 'processor' && <PeriodRow title="Average processor use" path={metric('cpu')} fmt={percent} yMax={100} area />}
      {active === 'netstats' && NETSTAT_GROUPS.map(group => {
        const ids = netstats.filter(e => e.name.startsWith(group.prefix)).map(e => e.id)
        return ids.length > 0 && <PeriodRow key={group.title} title={group.title} path={`${metric('entities')}&ids=${ids.join(',')}`} fmt={group.fmt} unit={group.title === 'TCP connections open' ? 'number' : 'persec'} />
      })}
      {active === 'poller' && (
        <>
          <PeriodRow title="Time to poll this device" path={metric('poll')} fmt={seconds} area />
          <PollTimings deviceId={deviceId} />
        </>
      )}
      {active === 'streaming' && <div className="grid"><StreamingTelemetry deviceId={deviceId} isAdmin={isAdmin} /></div>}
    </>
  )
}
