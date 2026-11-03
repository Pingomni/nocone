import { ConfigBackup } from '../components/ConfigBackup'
import { PortHeatmap } from '../components/PortHeatmap'
import { StreamingTelemetry } from '../components/StreamingTelemetry'
import { TopTalkers } from '../components/TopTalkers'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { useState } from 'react'
import { Link, useNavigate, useParams } from 'react-router-dom'
import { RangeSelect, type Range } from '../charts/RangeSelect'
import { UPlotChart } from '../charts/UPlotChart'
import { AlertTable } from './Alerts'
import { EntityTabs } from './Entities'
import { Card, Confirm, DeviceStatus, Events, Meter, PortStatus, Tile, usePageTitle } from '../components/ui'
import { api } from '../lib/api'
import { ago, bits, count, duration, speed } from '../lib/format'
import { deviceName, type Alert, type Device, type DeviceEvent, type Port, type RangeResult } from '../lib/types'

const use = (p: Port) => (p.speed_bps > 0 ? (Math.max(p.in_bps, p.out_bps) / p.speed_bps) * 100 : 0)

export function DeviceDetail({ canWrite, canPoll, canMaintain, canAck, isAdmin }: { canWrite: boolean; canPoll: boolean; canMaintain: boolean; canAck: boolean; isAdmin: boolean }) {
  const { id = '' } = useParams()
  const navigate = useNavigate()
  const queryClient = useQueryClient()
  const [range, setRange] = useState<Range>('1h')
  const [confirming, setConfirming] = useState(false)
  const [selectedPort, setSelectedPort] = useState<string | null>(null)
  const base = `/devices/${id}`
  const device = useQuery({ queryKey: ['device', id], queryFn: () => api.get<Device>(base), refetchInterval: 10_000 })
  const ports = useQuery({ queryKey: ['device-ports', id], queryFn: () => api.get<Port[]>(`${base}/ports`), refetchInterval: 15_000 })
  const events = useQuery({ queryKey: ['device-events', id], queryFn: () => api.get<DeviceEvent[]>(`${base}/events`), refetchInterval: 15_000 })
  const [compare, setCompare] = useState(false)
  const traffic = useQuery({ queryKey: ['device-traffic', id, range, compare], queryFn: () => api.get<RangeResult>(`${base}/metrics?kind=traffic&range=${range}${compare ? '&compare=1' : ''}`), refetchInterval: 30_000, placeholderData: prev => prev })
  const cpu = useQuery({ queryKey: ['device-cpu', id, range], queryFn: () => api.get<RangeResult>(`${base}/metrics?kind=cpu&range=${range}`), refetchInterval: 30_000, placeholderData: prev => prev })
  const alerts = useQuery({ queryKey: ['device-alerts', id], queryFn: () => api.get<Alert[]>(`/alerts?device=${id}`), refetchInterval: 15_000 })
  const portTraffic = useQuery({
    queryKey: ['port-traffic', id, selectedPort, range],
    queryFn: () => api.get<RangeResult>(`${base}/metrics?kind=traffic&port=${selectedPort}&range=${range}`),
    enabled: !!selectedPort,
    refetchInterval: 30_000,
  })
  const poll = useMutation({ mutationFn: () => api.post(`${base}/poll`) })
  const maintenance = useMutation({
    mutationFn: (minutes: number) => api.post(`${base}/maintenance`, { minutes }),
    onSuccess: () => queryClient.invalidateQueries({ queryKey: ['device', id] }),
  })
  const remove = useMutation({
    mutationFn: () => api.delete(base),
    onSuccess: () => {
      queryClient.removeQueries({ queryKey: ['device', id] })
      queryClient.invalidateQueries({ queryKey: ['devices'] })
      queryClient.invalidateQueries({ queryKey: ['overview'] })
      navigate('/devices')
    },
  })
  usePageTitle(device.data ? deviceName(device.data) : 'Device')

  if (device.isPending) return <p role="status">Loading…</p>
  if (device.isError) return <div className="card empty"><h2>{device.error.message}</h2><Link className="btn" to="/devices">Back to devices</Link></div>
  const d = device.data
  const portList = ports.data ?? []
  const inTotal = portList.reduce((sum, p) => sum + p.in_bps, 0)
  const outTotal = portList.reduce((sum, p) => sum + p.out_bps, 0)
  const selected = portList.find(p => p.id === selectedPort)
  const sorted = [...portList].sort((a, b) => use(b) - use(a) || a.if_index - b.if_index)

  return (
    <>
      <div className="head">
        <h1><span className="mono" style={{ fontSize: 21, fontWeight: 600 }}>{deviceName(d)}</span><span className="sub">{d.sys_descr || d.host}</span></h1>
        <DeviceStatus device={d} />
        {canPoll && <button className="btn" disabled={poll.isPending} onClick={() => poll.mutate()}>Poll now</button>}
        {canWrite && <Link className="btn" to={`/devices/${id}/edit`}>Edit</Link>}
        {canMaintain && (d.maintenance_until
          ? <button className="btn" disabled={maintenance.isPending} onClick={() => maintenance.mutate(0)}>End maintenance</button>
          : <select className="btn" aria-label="Start maintenance" value="" disabled={maintenance.isPending} onChange={e => e.target.value && maintenance.mutate(Number(e.target.value))}>
              <option value="">Maintenance…</option>
              <option value="60">1 hour</option>
              <option value="240">4 hours</option>
              <option value="1440">24 hours</option>
            </select>)}
        {canWrite && <button className="btn danger" onClick={() => setConfirming(true)}>Delete</button>}
      </div>
      {d.maintenance_until && <div className="warn" style={{ marginBottom: 14 }} role="status">In maintenance until {new Date(d.maintenance_until).toLocaleString()}. New alerts and notifications are held.</div>}
      {(d.status === 'down' || d.status === 'snmp_down') && <div className="notice" role="alert">{d.status_reason || 'The device is not responding.'}</div>}
      {remove.isError && <div className="notice" role="alert">{remove.error.message}</div>}
      <div className="grid">
        {!!alerts.data?.length && <Card className="s12" title="Active alerts"><AlertTable alerts={alerts.data} canAck={canAck} hideDevice /></Card>}
        <section className="card s12">
          <dl className="facts">
            <div><dt>Type</dt><dd>{d.vendor ? `${d.vendor}${d.device_type ? `, ${d.device_type}` : ''}` : 'Generic SNMP device'}</dd></div>
            <div><dt>Latency</dt><dd>{d.latency_ms == null ? '–' : `${d.latency_ms.toFixed(1)} ms`}</dd></div>
            <div><dt>Address</dt><dd className="mono">{d.host}:{d.port}</dd></div>
            <div><dt>Location</dt><dd>{d.sys_location || '–'}</dd></div>
            <div><dt>Contact</dt><dd>{d.sys_contact || '–'}</dd></div>
            <div><dt>Protocol</dt><dd>SNMP v{d.snmp_version}, every {d.poll_interval_s} s</dd></div>
            <div><dt>Uptime</dt><dd>{d.status === 'up' ? duration(d.uptime_s) : '–'}</dd></div>
            <div><dt>Last polled</dt><dd>{ago(d.last_polled_at)}{d.last_polled_at && `, ${d.last_poll_ms} ms`}</dd></div>
          </dl>
        </section>
        <Tile label="CPU" value={d.cpu_percent == null ? '–' : `${Math.round(d.cpu_percent)}%`} detail={d.cpu_percent == null ? 'Not reported by this device' : 'Average of all processors'} />
        <Tile label="Ports up" value={`${count(d.ports_up)}`} detail={`of ${count(d.ports_total)} · ${count(d.ports_down)} down`} />
        <Tile label="Inbound now" value={bits(inTotal)} detail="All ports" />
        <Tile label="Outbound now" value={bits(outTotal)} detail="All ports" />

        <Card className="s8" title="Device traffic" action={<><label className="check" style={{ fontWeight: 400 }}><input type="checkbox" checked={compare} onChange={e => setCompare(e.target.checked)} /> Compare with previous period</label><RangeSelect value={range} onChange={setRange} /></>}>
          <div className="chart"><UPlotChart data={traffic.data} colors={['--series-1', '--series-2', '--series-3', '--axis']} fmt={bits} area showPercentile label="Device traffic over time" /></div>
        </Card>
        <Card className="s4" title="Recent events"><Events events={events.data ?? []} /></Card>
        <TopTalkers deviceId={d.id} />
        {isAdmin && <ConfigBackup deviceId={d.id} />}
        <StreamingTelemetry deviceId={d.id} isAdmin={isAdmin} />

        {selected && (
          <Card className="s12" title={`Port ${selected.name || `#${selected.if_index}`}`} note={selected.alias} action={<button className="btn small" onClick={() => setSelectedPort(null)}>Close</button>}>
            <div className="chart"><UPlotChart data={portTraffic.data} colors={['--series-1', '--series-2']} fmt={bits} area showPercentile label={`Traffic on port ${selected.name}`} /></div>
          </Card>
        )}
        <PortHeatmap ports={portList} onSelect={setSelectedPort} />
        <Card className="s12" title="Ports" note={`${count(portList.length)}, busiest first. Select a port to see its graph.`}>
          {portList.length === 0 ? <p className="dim">No ports found yet.</p> : (
            <div className="tbl">
              <table>
                <thead><tr><th>Port</th><th>Description</th><th>Status</th><th className="num">Speed</th><th className="num">In</th><th className="num">Out</th><th className="num">Peak use</th><th /><th className="num">Errors</th></tr></thead>
                <tbody>
                  {sorted.map(p => (
                    <tr key={p.id}>
                      <td className="mono nw"><button className="link" aria-pressed={selectedPort === p.id} onClick={() => setSelectedPort(selectedPort === p.id ? null : p.id)}>{p.name || `#${p.if_index}`}</button></td>
                      <td className="dim">{p.alias || '–'}</td>
                      <td><PortStatus port={p} /></td>
                      <td className="num">{speed(p.speed_bps)}</td>
                      <td className="num nw">{bits(p.in_bps)}</td>
                      <td className="num nw">{bits(p.out_bps)}</td>
                      <td className="num">{p.speed_bps > 0 ? `${use(p).toFixed(0)}%` : '–'}</td>
                      <td style={{ width: 120 }}>{p.speed_bps > 0 && <Meter percent={use(p)} />}</td>
                      <td className="num">{count(p.in_errors + p.out_errors)}</td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          )}
        </Card>
        <EntityTabs deviceId={id} range={range} />
        {d.cpu_percent != null && (
          <Card className="s12" title="CPU">
            <div className="chart small"><UPlotChart data={cpu.data} colors={['--series-1']} fmt={v => `${Math.round(v)}%`} yMax={100} label="CPU over time" /></div>
          </Card>
        )}
      </div>
      <Confirm open={confirming} title={`Delete ${deviceName(d)}?`} body="Polling stops, and its ports and events are removed. Stored graphs are kept until they age out." confirm="Delete device" busy={remove.isPending} onConfirm={() => remove.mutate()} onCancel={() => setConfirming(false)} />
    </>
  )
}
