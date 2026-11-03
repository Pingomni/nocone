import { ArrowDownUp, Cpu, Network, Radio, Server, Timer } from 'lucide-react'
import { StreamingTelemetry } from '../components/StreamingTelemetry'
import { bits, duration } from '../lib/format'
import type { Entity } from '../lib/types'
import { PeriodRow } from './PeriodGraphs'
import { Subnav, useSubsection } from './Subnav'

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

export function GraphsTab({ deviceId, isAdmin, entities }: { deviceId: string; isAdmin: boolean; entities: Entity[] }) {
  const netstats = entities.filter(e => e.kind === 'netstat')
  const items = ITEMS.filter(item => item.key !== 'netstats' || netstats.length > 0)
  const [active, open] = useSubsection(items)
  const metric = (kind: string) => `/devices/${deviceId}/metrics?kind=${kind}`
  return (
    <>
      <Subnav label="Graph sections" items={items} active={active} onOpen={open} />
      {active === 'system' && (
        <>
          <PeriodRow title="Availability" path={metric('availability')} fmt={percent} yMax={100} area note="Share of polls answered" />
          <PeriodRow title="Uptime" path={metric('uptime')} fmt={days} area note="Starts when this version is installed" />
          <PeriodRow title="Latency" path={metric('latency')} fmt={milliseconds} />
        </>
      )}
      {active === 'traffic' && <PeriodRow title="Traffic, all ports" path={metric('traffic')} fmt={bits} area mirror note="Traffic that crosses two devices counts twice" />}
      {active === 'processor' && <PeriodRow title="Average processor use" path={metric('cpu')} fmt={percent} yMax={100} area />}
      {active === 'netstats' && NETSTAT_GROUPS.map(group => {
        const ids = netstats.filter(e => e.name.startsWith(group.prefix)).map(e => e.id)
        return ids.length > 0 && <PeriodRow key={group.title} title={group.title} path={`${metric('entities')}&ids=${ids.join(',')}`} fmt={group.fmt} />
      })}
      {active === 'poller' && <PeriodRow title="Time to poll this device" path={metric('poll')} fmt={seconds} area />}
      {active === 'streaming' && <div className="grid"><StreamingTelemetry deviceId={deviceId} isAdmin={isAdmin} /></div>}
    </>
  )
}
