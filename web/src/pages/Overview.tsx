import { useQuery } from '@tanstack/react-query'
import { useState } from 'react'
import { Link } from 'react-router-dom'
import { RangeSelect, type Range } from '../charts/RangeSelect'
import { UPlotChart } from '../charts/UPlotChart'
import { AlertsRaised } from '../components/AlertsRaised'
import { CountUp, LiveDevices, RefreshBar, RoleTile, Ring, TrafficSpark } from '../components/Live'
import { Card, DeviceStatus, Events, Status, Tile, usePageTitle } from '../components/ui'
import { api } from '../lib/api'
import { bits, count } from '../lib/format'
import { deviceName, type Alert, type Overview as Data, type Problem, type RangeResult } from '../lib/types'
import { AttentionList, groupAlerts } from '../components/Attention'
import { alertSilenced } from './Alerts'

// The answer to "is my network OK?", before any numbers.
function healthOf(o: Data, problems: Problem[], fresh: Alert[]) {
  const urgent = o.devices_unreachable + problems.filter(p => p.severity === 'critical').length + fresh.filter(a => a.severity === 'critical').length
  const parts = [
    o.devices_down > 0 ? `${count(o.devices_down)} ${o.devices_down === 1 ? 'device' : 'devices'} not answering` : '',
    problems.length > 0 ? `${count(problems.length)} ${problems.length === 1 ? 'problem' : 'problems'}` : '',
    o.customer_links_down > 0 ? `${count(o.customer_links_down)} customer ${o.customer_links_down === 1 ? 'link' : 'links'} down` : '',
    fresh.length > 0 ? `${count(fresh.length)} new ${fresh.length === 1 ? 'alert' : 'alerts'}` : '',
  ].filter(Boolean)
  if (parts.length === 0) return { kind: 'good' as const, word: 'All clear', title: 'Everything is working', detail: `${count(o.devices_up)} ${o.devices_up === 1 ? 'device' : 'devices'} up, and nothing needs attention.` }
  return { kind: urgent > 0 ? 'critical' as const : 'serious' as const, word: urgent > 0 ? 'Needs attention now' : 'Needs attention', title: parts.join(', '), detail: '' }
}

export function Overview({ canWrite, canAck }: { canWrite: boolean; canAck: boolean }) {
  usePageTitle('Overview')
  const [range, setRange] = useState<Range>('1h')
  const alerts = useQuery({ queryKey: ['alerts'], queryFn: () => api.get<Alert[]>('/alerts'), refetchInterval: 15_000 })
  const overview = useQuery({ queryKey: ['overview'], queryFn: () => api.get<Data>('/overview'), refetchInterval: 15_000 })
  const problems = useQuery({ queryKey: ['problems', 'overview'], queryFn: () => api.get<Problem[]>('/problems'), refetchInterval: 30_000 })
  const traffic = useQuery({ queryKey: ['overview-traffic', range], queryFn: () => api.get<RangeResult>(`/overview/traffic?range=${range}`), refetchInterval: 30_000, placeholderData: prev => prev })

  if (overview.isPending) return <p role="status" className="loading">Loading…</p>
  if (overview.isError) return <div className="notice" role="alert">{overview.error.message}</div>
  const o = overview.data
  const firing = alerts.data ?? []
  const critical = firing.filter(a => a.severity === 'critical').length
  const serious = firing.filter(a => a.severity === 'serious').length
  const worst = critical ? 'var(--critical)' : serious ? 'var(--serious)' : 'var(--warning)'
  const hardDown = o.devices_unreachable
  const open = (problems.data ?? []).filter(p => !p.acked_at)
  const fresh = firing.filter(a => !a.acked_at && !alertSilenced(a))
  const attention = (problems.data ?? []).length + groupAlerts(firing).length
  const banner = healthOf(o, open, fresh)
  const pct = (n: number) => `${n.toFixed(1)}%`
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
      <RefreshBar at={overview.dataUpdatedAt} every={15_000} />
      <div className={`health-banner ${banner.kind}`} role="status">
        <Status kind={banner.kind}>{banner.word}</Status>
        <span><strong>{banner.title}</strong>{banner.detail && <small>{banner.detail}</small>}</span>
      </div>
      <div className="grid live">
        <RoleTile role="uplink" total={o.uplink} range={range} />
        <RoleTile role="exchange" total={o.exchange} range={range} />
        <Tile label="Devices up" value={<CountUp value={o.devices_up} format={n => count(Math.round(n))} />} visual={<Ring parts={[{ value: o.devices_up, color: 'var(--good)', label: 'up' }, { value: o.devices_total - o.devices_up - hardDown, color: 'var(--warning)', label: 'not answering or waiting' }, { value: hardDown, color: 'var(--critical)', label: 'down' }]} />} detail={`of ${count(o.devices_total)} · ${count(o.devices_down)} down`} />
        <Tile label="Ports up" value={o.ports_total ? <CountUp value={(o.ports_up / o.ports_total) * 100} format={pct} /> : '–'} visual={<Ring parts={[{ value: o.ports_up, color: 'var(--good)', label: 'up' }, { value: o.ports_down, color: 'var(--serious)', label: 'down' }, { value: o.ports_total - o.ports_up - o.ports_down, color: 'var(--neutral)', label: 'disabled' }]} />} detail={`${count(o.ports_up)} of ${count(o.ports_total)} · ${count(o.ports_down)} down, on devices that are up`} />
        <Tile label="Active alerts" value={<CountUp value={firing.length} format={n => count(Math.round(n))} />} visual={<Ring pulse={firing.length ? worst : undefined} parts={firing.length ? [{ value: critical, color: 'var(--critical)', label: 'critical' }, { value: serious, color: 'var(--serious)', label: 'serious' }, { value: firing.length - critical - serious, color: 'var(--warning)', label: 'warning' }] : [{ value: 1, color: 'var(--good)', label: 'all clear' }]} />} detail={firing.length ? `${count(critical)} critical · ${count(serious)} serious · ${count(firing.length - critical - serious)} warning` : 'Nothing needs attention'} />
        <Tile label="Traffic now" value={<CountUp value={o.in_bps} format={bits} />} unit="in" visual={<TrafficSpark data={traffic.data} />} detail={`${bits(o.out_bps)} out · all ports`} />

        {attention > 0 && (
          <Card className="s12" title="What needs attention" note={attention > 6 ? `Most urgent first` : undefined} action={<Link className="btn small" to="/alerts">View all {count(attention)}</Link>}>
            <AttentionList problems={problems.data ?? []} alerts={firing} canAck={canAck} limit={6} />
          </Card>
        )}

        <Card className="s8" title="Traffic, all ports" note="Traffic that crosses two devices counts twice">
          <div className="chart"><UPlotChart data={traffic.data} colors={['--series-1', '--series-2']} fmt={bits} area label="Total traffic over time" /></div>
        </Card>
        <Card className="s4" title="What changed recently"><Events events={o.events} showDevice /></Card>
        <Card className="s12" title="Live network" note={<span className="flow-key"><i className="in" />Inbound <i className="out" />Outbound · dots speed up with traffic{o.devices_total > o.devices.length ? ` · ${count(o.devices.length)} of ${count(o.devices_total)}` : ''}</span>} action={<Link className="btn small" to="/devices">All devices</Link>}>
          <LiveDevices devices={o.devices} />
        </Card>
        <AlertsRaised />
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
