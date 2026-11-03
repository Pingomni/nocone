import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { useState } from 'react'
import { Link, useNavigate, useParams, useSearchParams } from 'react-router-dom'
import { RangeSelect, type Range } from '../charts/RangeSelect'
import { UPlotChart } from '../charts/UPlotChart'
import { ConfigBackup } from '../components/ConfigBackup'
import { PortHeatmap } from '../components/PortHeatmap'
import { StreamingTelemetry } from '../components/StreamingTelemetry'
import { TopTalkers } from '../components/TopTalkers'
import { Card, Confirm, DeviceStatus, Meter, PortStatus, usePageTitle } from '../components/ui'
import { AlertLog, EventLog } from '../device/ActivityLog'
import { HealthPanel } from '../device/HealthPanel'
import { PortsPanel } from '../device/PortsPanel'
import { api } from '../lib/api'
import { ago, bits, count, duration, speed } from '../lib/format'
import { deviceName, type Alert, type Device, type DeviceEvent, type Entity, type Port, type RangeResult } from '../lib/types'
import { AlertTable } from './Alerts'
import { EntityTabs } from './Entities'

const use = (p: Port) => (p.speed_bps > 0 ? (Math.max(p.in_bps, p.out_bps) / p.speed_bps) * 100 : 0)
const percent = (v: number) => `${Math.round(v)}%`
const ms = (v: number) => `${v.toFixed(1)} ms`

const HEALTH_KINDS = ['processor', 'memory', 'storage', 'sensor', 'status', 'power', 'load', 'diskio', 'printer_supply']
const INVENTORY_KINDS = ['inventory', 'virtual_machine', 'service']

function vendorMark(d: Device) {
  return (d.vendor || d.sys_name || d.host).trim().charAt(0).toUpperCase()
}

function Facts({ d }: { d: Device }) {
  const rows: [string, React.ReactNode, boolean?][] = [
    ['Vendor', d.vendor || 'Generic SNMP device'],
    ['Type', d.device_type ? d.device_type.charAt(0).toUpperCase() + d.device_type.slice(1) : '–'],
    ['System', d.sys_descr || '–'],
    ['System name', d.sys_name || '–'],
    ['Location', d.sys_location || '–'],
    ['Contact', d.sys_contact || '–'],
    ['Address', `${d.host}:${d.port}`, true],
    ['Uptime', d.status === 'up' ? duration(d.uptime_s) : '–'],
    ['Last restart', d.status === 'up' && d.uptime_s > 0 && d.last_polled_at ? new Date(new Date(d.last_polled_at).getTime() - d.uptime_s * 1000).toLocaleString() : '–'],
    ['Polling', `SNMP v${d.snmp_version}, every ${d.poll_interval_s} s${d.collector_site ? `, from ${d.collector_site}` : ''}`],
    ['Last polled', d.last_polled_at ? `${ago(d.last_polled_at)}, took ${d.last_poll_ms} ms` : 'Not yet'],
    ['Latency', d.latency_ms == null ? '–' : ms(d.latency_ms)],
  ]
  return (
    <section className="panel">
      <h2 className="panel-title">About this device</h2>
      <dl className="device-facts">
        {rows.map(([label, value, mono]) => <div key={label}><dt>{label}</dt><dd className={mono ? 'mono' : undefined}>{value}</dd></div>)}
      </dl>
    </section>
  )
}

function MiniGraph({ title, data, fmt, yMax, colors = ['--series-1'] }: { title: string; data: RangeResult | undefined; fmt: (v: number) => string; yMax?: number; colors?: string[] }) {
  return (
    <section className="panel">
      <h2 className="panel-title">{title}</h2>
      <div className="chart mini"><UPlotChart data={data} colors={colors} fmt={fmt} yMax={yMax} label={title} compact /></div>
    </section>
  )
}

export function DeviceDetail({ canWrite, canPoll, canMaintain, canAck, isAdmin }: { canWrite: boolean; canPoll: boolean; canMaintain: boolean; canAck: boolean; isAdmin: boolean }) {
  const { id = '' } = useParams()
  const navigate = useNavigate()
  const queryClient = useQueryClient()
  const [params, setParams] = useSearchParams()
  const tab = params.get('tab') ?? 'overview'
  const openTab = (next: string) => setParams(next === 'overview' ? {} : { tab: next })
  const [range, setRange] = useState<Range>('24h')
  const [confirming, setConfirming] = useState(false)
  const [selectedPort, setSelectedPort] = useState<string | null>(null)
  const [compare, setCompare] = useState(false)
  const base = `/devices/${id}`
  const device = useQuery({ queryKey: ['device', id], queryFn: () => api.get<Device>(base), refetchInterval: 10_000 })
  const ports = useQuery({ queryKey: ['device-ports', id], queryFn: () => api.get<Port[]>(`${base}/ports`), refetchInterval: 15_000 })
  const events = useQuery({ queryKey: ['device-events', id], queryFn: () => api.get<DeviceEvent[]>(`${base}/events`), refetchInterval: 15_000 })
  const entities = useQuery({ queryKey: ['device-entities', id], queryFn: () => api.get<Entity[]>(`${base}/entities`), refetchInterval: 60_000 })
  const traffic = useQuery({ queryKey: ['device-traffic', id, range, compare], queryFn: () => api.get<RangeResult>(`${base}/metrics?kind=traffic&range=${range}${compare ? '&compare=1' : ''}`), refetchInterval: 30_000, placeholderData: prev => prev })
  const cpu = useQuery({ queryKey: ['device-cpu', id, range], queryFn: () => api.get<RangeResult>(`${base}/metrics?kind=cpu&range=${range}`), refetchInterval: 30_000, placeholderData: prev => prev })
  const latency = useQuery({ queryKey: ['device-latency', id, range], queryFn: () => api.get<RangeResult>(`${base}/metrics?kind=latency&range=${range}`), refetchInterval: 30_000, placeholderData: prev => prev })
  const memoryEntity = entities.data?.find(e => e.kind === 'memory' && e.value != null)
  const memory = useQuery({
    queryKey: ['device-memory', id, memoryEntity?.id, range],
    enabled: !!memoryEntity,
    refetchInterval: 60_000,
    placeholderData: prev => prev,
    queryFn: () => api.get<RangeResult>(`${base}/metrics?kind=entity&entity=${memoryEntity?.id}&range=${range}`),
  })
  const alerts = useQuery({ queryKey: ['device-alerts', id], queryFn: () => api.get<Alert[]>(`/alerts?device=${id}`), refetchInterval: 15_000 })
  const resolved = useQuery({ queryKey: ['device-alert-history', id], queryFn: () => api.get<Alert[]>(`/alerts/history?device=${id}`), refetchInterval: 60_000 })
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
  const entityList = entities.data ?? []
  const selected = portList.find(p => p.id === selectedPort)
  const sorted = [...portList].sort((a, b) => use(b) - use(a) || a.if_index - b.if_index)
  const inTotal = portList.reduce((sum, p) => sum + p.in_bps, 0)
  const outTotal = portList.reduce((sum, p) => sum + p.out_bps, 0)
  const openAlerts = alerts.data ?? []
  const has = (kinds: string[]) => entityList.some(e => kinds.includes(e.kind))
  const hasNetwork = entityList.some(e => !HEALTH_KINDS.includes(e.kind) && !INVENTORY_KINDS.includes(e.kind))
  const tabs = [
    { key: 'overview', label: 'Overview', show: true },
    { key: 'graphs', label: 'Graphs', show: true },
    { key: 'health', label: 'Health', show: has(HEALTH_KINDS) },
    { key: 'ports', label: `Ports (${count(portList.length)})`, show: true },
    { key: 'network', label: 'Network', show: hasNetwork },
    { key: 'inventory', label: 'Inventory', show: has(INVENTORY_KINDS) },
    { key: 'logs', label: 'Logs', show: true },
    { key: 'alerts', label: openAlerts.length ? `Alerts (${openAlerts.length})` : 'Alerts', show: true },
  ].filter(t => t.show)
  const active = tabs.some(t => t.key === tab) ? tab : 'overview'
  const openPort = (portId: string) => { setSelectedPort(portId); openTab('ports') }

  return (
    <>
      <header className="device-hero">
        <div className="device-identity">
          <span className="device-mark" aria-hidden="true">{vendorMark(d)}</span>
          <div className="device-title">
            <h1>{deviceName(d)}</h1>
            <p>{[d.vendor, d.sys_location].filter(Boolean).join(' · ') || d.host}</p>
          </div>
          <DeviceStatus device={d} />
        </div>
        <div className="device-actions">
          <span className="device-rate" aria-label={`Now ${bits(inTotal)} in and ${bits(outTotal)} out`}><i className="in" />{bits(inTotal)}<i className="out" />{bits(outTotal)}</span>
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
      </header>
      <nav className="device-tabs" aria-label="Device sections">
        {tabs.map(t => <button type="button" key={t.key} aria-current={t.key === active ? 'page' : undefined} onClick={() => openTab(t.key)}>{t.label}</button>)}
      </nav>
      {d.maintenance_until && <div className="warn" style={{ marginBottom: 14 }} role="status">In maintenance until {new Date(d.maintenance_until).toLocaleString()}. New alerts and notifications are held.</div>}
      {(d.status === 'down' || d.status === 'snmp_down') && <div className="notice" role="alert">{d.status_reason || 'The device is not responding.'}</div>}
      {remove.isError && <div className="notice" role="alert">{remove.error.message}</div>}

      {active === 'overview' && (
        <div className="device-layout">
          <div className="device-col">
            <Facts d={d} />
            {cpu.data?.series.length ? <MiniGraph title="Processors" data={cpu.data} fmt={percent} yMax={100} /> : null}
            {memoryEntity && <MiniGraph title="Memory" data={memory.data} fmt={percent} yMax={100} />}
            <MiniGraph title="Latency" data={latency.data} fmt={ms} />
          </div>
          <div className="device-col">
            <PortsPanel ports={portList} traffic={traffic.data} onOpenPorts={() => openTab('ports')} onSelect={openPort} />
            <section className="panel">
              <h2 className="panel-title">Alert log<button type="button" className="btn small" onClick={() => openTab('alerts')}>All alerts</button></h2>
              <AlertLog active={openAlerts} resolved={resolved.data ?? []} limit={8} />
            </section>
            <section className="panel">
              <h2 className="panel-title">Events<button type="button" className="btn small" onClick={() => openTab('logs')}>All events</button></h2>
              <EventLog events={events.data ?? []} limit={12} />
            </section>
          </div>
          <div className="device-col">
            <HealthPanel deviceId={id} entities={entityList} cpu={cpu.data} onOpenHealth={() => openTab('health')} />
          </div>
        </div>
      )}

      {active === 'graphs' && (
        <div className="grid">
          <Card className="s12" title="Traffic" action={<><label className="check" style={{ fontWeight: 400 }}><input type="checkbox" checked={compare} onChange={e => setCompare(e.target.checked)} /> Compare with previous period</label><RangeSelect value={range} onChange={setRange} /></>}>
            <div className="chart"><UPlotChart data={traffic.data} colors={['--series-1', '--series-2', '--series-3', '--axis']} fmt={bits} area showPercentile label="Device traffic over time" /></div>
          </Card>
          {!!cpu.data?.series.length && <Card className="s6" title="Processors"><div className="chart small"><UPlotChart data={cpu.data} colors={['--series-1']} fmt={percent} yMax={100} label="CPU over time" /></div></Card>}
          {memoryEntity && <Card className="s6" title="Memory"><div className="chart small"><UPlotChart data={memory.data} colors={['--series-1']} fmt={percent} yMax={100} label="Memory over time" /></div></Card>}
          <Card className="s6" title="Latency"><div className="chart small"><UPlotChart data={latency.data} colors={['--series-1']} fmt={ms} label="Latency over time" /></div></Card>
          <StreamingTelemetry deviceId={d.id} isAdmin={isAdmin} />
        </div>
      )}

      {active === 'health' && <div className="grid"><EntityTabs deviceId={id} range={range} only={['Health']} /></div>}

      {active === 'ports' && (
        <div className="grid">
          {selected && (
            <Card className="s12" title={`Port ${selected.name || `#${selected.if_index}`}`} note={selected.alias} action={<><RangeSelect value={range} onChange={setRange} /><button className="btn small" onClick={() => setSelectedPort(null)}>Close</button></>}>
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
          <TopTalkers deviceId={d.id} />
        </div>
      )}

      {active === 'network' && <div className="grid"><EntityTabs deviceId={id} range={range} exclude={['Health', 'Inventory']} /></div>}
      {active === 'inventory' && <div className="grid"><EntityTabs deviceId={id} range={range} only={['Inventory']} /></div>}

      {active === 'logs' && (
        <div className="grid">
          <section className="panel s12"><h2 className="panel-title">Events</h2><EventLog events={events.data ?? []} /></section>
          {isAdmin && <ConfigBackup deviceId={d.id} />}
        </div>
      )}

      {active === 'alerts' && (
        <div className="grid">
          <Card className="s12" title="Active alerts">{openAlerts.length ? <AlertTable alerts={openAlerts} canAck={canAck} hideDevice /> : <p className="dim">Nothing needs attention.</p>}</Card>
          <section className="panel s12"><h2 className="panel-title">History</h2><AlertLog active={[]} resolved={resolved.data ?? []} /></section>
        </div>
      )}
      <Confirm open={confirming} title={`Delete ${deviceName(d)}?`} body="Polling stops, and its ports and events are removed. Stored graphs are kept until they age out." confirm="Delete device" busy={remove.isPending} onConfirm={() => remove.mutate()} onCancel={() => setConfirming(false)} />
    </>
  )
}
