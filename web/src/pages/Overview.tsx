import { useQuery } from '@tanstack/react-query'
import { useState } from 'react'
import { Link } from 'react-router-dom'
import { RangeSelect, type Range } from '../charts/RangeSelect'
import { UPlotChart } from '../charts/UPlotChart'
import { AlertsRaised } from '../components/AlertsRaised'
import { Card, DeviceStatus, Events, Tile, usePageTitle } from '../components/ui'
import { api } from '../lib/api'
import { bits, count } from '../lib/format'
import { deviceName, type Alert, type Overview as Data, type RangeResult } from '../lib/types'
import { AlertTable } from './Alerts'

export function Overview({ canWrite }: { canWrite: boolean }) {
  usePageTitle('Overview')
  const [range, setRange] = useState<Range>('1h')
  const alerts = useQuery({ queryKey: ['alerts'], queryFn: () => api.get<Alert[]>('/alerts'), refetchInterval: 15_000 })
  const overview = useQuery({ queryKey: ['overview'], queryFn: () => api.get<Data>('/overview'), refetchInterval: 15_000 })
  const traffic = useQuery({ queryKey: ['overview-traffic', range], queryFn: () => api.get<RangeResult>(`/overview/traffic?range=${range}`), refetchInterval: 30_000, placeholderData: prev => prev })

  if (overview.isPending) return <p role="status">Loading…</p>
  if (overview.isError) return <div className="notice" role="alert">{overview.error.message}</div>
  const o = overview.data
  const firing = alerts.data ?? []
  const critical = firing.filter(a => a.severity === 'critical').length
  const serious = firing.filter(a => a.severity === 'serious').length
  if (o.devices_total === 0) {
    return (
      <div className="card empty">
        <h2>No devices yet</h2>
        <p>Add a router or switch to start monitoring your network.</p>
        {canWrite && <Link className="btn primary" to="/devices/new">Add your first device</Link>}
      </div>
    )
  }
  return (
    <>
      <div className="head">
        <h1>Network operations<span className="sub">Live data · refreshes every 15 seconds</span></h1>
        <RangeSelect value={range} onChange={setRange} />
      </div>
      <div className="grid">
        <Tile label="Devices up" value={count(o.devices_up)} detail={`of ${count(o.devices_total)} · ${count(o.devices_down)} down`} />
        <Tile label="Ports up" value={o.ports_total ? `${((o.ports_up / o.ports_total) * 100).toFixed(1)}%` : '–'} detail={`${count(o.ports_up)} of ${count(o.ports_total)} · ${count(o.ports_down)} down, on devices that are up`} />
        <Tile label="Active alerts" value={count(firing.length)} detail={firing.length ? `${count(critical)} critical · ${count(serious)} serious · ${count(firing.length - critical - serious)} warning` : 'Nothing needs attention'} />
        <Tile label="Traffic now" value={bits(o.in_bps)} unit="in" detail={`${bits(o.out_bps)} out · all ports`} />

        {firing.length > 0 && <Card className="s12" title="Active alerts" note={firing.length > 5 ? `5 of ${count(firing.length)}, most severe first` : undefined} action={<Link className="btn small" to="/alerts">View all</Link>}><AlertTable alerts={firing.slice(0, 5)} canAck={canWrite} /></Card>}

        <Card className="s8" title="Traffic, all ports" note="Traffic that crosses two devices counts twice">
          <div className="chart"><UPlotChart data={traffic.data} colors={['--series-1', '--series-2']} fmt={bits} area label="Total traffic over time" /></div>
        </Card>
        <AlertsRaised />
        <Card className="s4" title="Recent events"><Events events={o.events} showDevice /></Card>

        <Card className="s4" title="Busiest ports" note="By current use of port speed">
          {o.busiest_ports.length === 0 ? <p className="dim">No port data yet.</p> : (
            <div className="bars">
              {o.busiest_ports.map(p => {
                const percent = (Math.max(p.in_bps, p.out_bps) / p.speed_bps) * 100
                return (
                  <div className="bar-row" key={p.id}>
                    <Link to={`/devices/${p.device_id}/ports/${p.id}`} title={`${p.device_name} ${p.name}`}>{p.device_name} {p.name}</Link>
                    <div className="bar-track"><div className="bar-fill" style={{ width: `${Math.min(100, percent)}%` }} /></div>
                    <span className="val">{percent.toFixed(0)}%</span>
                  </div>
                )
              })}
            </div>
          )}
        </Card>
        <Card className="s4" title="Devices down" note={o.down.length ? count(o.down.length) : undefined}>
          {o.down.length === 0 ? <p className="dim">All devices are responding.</p> : (
            <div className="tbl"><table><tbody>
              {o.down.map(d => <tr key={d.id}><td className="nw"><Link to={`/devices/${d.id}`}>{deviceName(d)}</Link></td><td><DeviceStatus device={d} /></td><td className="dim">{d.status_reason}</td></tr>)}
            </tbody></table></div>
          )}
        </Card>
      </div>
    </>
  )
}
