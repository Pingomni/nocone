import { StreamingTelemetry } from '../components/StreamingTelemetry'
import { bits, duration } from '../lib/format'
import { PeriodRow } from './PeriodGraphs'
import { Subnav, useSubsection } from './Subnav'

const percent = (v: number) => `${v.toFixed(v >= 99.95 || v === 0 ? 0 : 1)}%`
const milliseconds = (v: number) => `${v.toFixed(1)} ms`
const seconds = (v: number) => (v >= 10 ? `${v.toFixed(0)} s` : `${v.toFixed(2)} s`)
const days = (v: number) => duration(v * 86400)

const ITEMS = [
  { key: 'system', label: 'System' },
  { key: 'traffic', label: 'Traffic' },
  { key: 'processor', label: 'Processor' },
  { key: 'poller', label: 'Polling' },
  { key: 'streaming', label: 'Streaming' },
]

export function GraphsTab({ deviceId, isAdmin }: { deviceId: string; isAdmin: boolean }) {
  const [active, open] = useSubsection(ITEMS)
  const metric = (kind: string) => `/devices/${deviceId}/metrics?kind=${kind}`
  return (
    <>
      <Subnav label="Graph sections" items={ITEMS} active={active} onOpen={open} />
      {active === 'system' && (
        <>
          <PeriodRow title="Availability" path={metric('availability')} fmt={percent} yMax={100} area note="Share of polls answered" />
          <PeriodRow title="Uptime" path={metric('uptime')} fmt={days} area note="Starts when this version is installed" />
          <PeriodRow title="Latency" path={metric('latency')} fmt={milliseconds} />
        </>
      )}
      {active === 'traffic' && <PeriodRow title="Traffic, all ports" path={metric('traffic')} fmt={bits} area note="Traffic that crosses two devices counts twice" />}
      {active === 'processor' && <PeriodRow title="Average processor use" path={metric('cpu')} fmt={percent} yMax={100} area />}
      {active === 'poller' && <PeriodRow title="Time to poll this device" path={metric('poll')} fmt={seconds} area />}
      {active === 'streaming' && <div className="grid"><StreamingTelemetry deviceId={deviceId} isAdmin={isAdmin} /></div>}
    </>
  )
}
